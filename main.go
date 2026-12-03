package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

type Task struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Version   string    `json:"version"`
	Total     int       `json:"total"`
	Success   int       `json:"success"`
	Failed    int       `json:"failed"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
}

var db *sql.DB

var startTime = time.Now()

func main() {
	dsn := os.Getenv("MYSQL_DSN")
	if dsn == "" {
		dsn = "root:CHANGE_ME@tcp(mysql-0.mysql:3306)/myota?parseTime=true&charset=utf8mb4"
	}

	var err error
	db, err = sql.Open("mysql", dsn)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(time.Hour)

	if err := waitForDB(60 * time.Second); err != nil {
		log.Fatalf("database not ready: %v", err)
	}
	if err := initSchema(); err != nil {
		log.Fatalf("init schema: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", handleHealthz)
	mux.HandleFunc("/readyz", handleReadyz)
	mux.HandleFunc("/metrics", handleMetrics)
	mux.HandleFunc("/api/v1/tasks", handleTasks)
	mux.HandleFunc("/api/v1/tasks/", handleTaskByID)

	log.Println("MyOTA server listening on :8080")
	log.Fatal(http.ListenAndServe(":8080", withLogging(mux)))
}

// 等数据库就绪（K8s 里 Pod 可能比 MySQL 先启动）
func waitForDB(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if err := db.Ping(); err == nil {
			log.Println("database connected")
			return nil
		}
		log.Println("waiting for database...")
		time.Sleep(2 * time.Second)
	}
	return fmt.Errorf("timeout after %s", timeout)
}

func initSchema() error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS tasks (
		id VARCHAR(64) PRIMARY KEY,
		name VARCHAR(128),
		version VARCHAR(64),
		total INT,
		success INT DEFAULT 0,
		failed INT DEFAULT 0,
		status VARCHAR(32),
		created_at DATETIME
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	return err
}

// 存活探针：只要进程在就返回 200（不查数据库！）
func handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ok"))
}

// 就绪探针：数据库连不上就不接流量
func handleReadyz(w http.ResponseWriter, r *http.Request) {
	if err := db.Ping(); err != nil {
		http.Error(w, "db not reachable", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ready"))
}

func handleTasks(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		var in struct {
			Name    string `json:"name"`
			Version string `json:"version"`
			Total   int    `json:"total"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		if in.Total <= 0 {
			in.Total = 100
		}
		id := fmt.Sprintf("task-%d", time.Now().UnixNano())
		t := &Task{ID: id, Name: in.Name, Version: in.Version,
			Total: in.Total, Status: "created", CreatedAt: time.Now()}

		_, err := db.Exec(`INSERT INTO tasks (id,name,version,total,success,failed,status,created_at)
			VALUES (?,?,?,?,?,?,?,?)`,
			t.ID, t.Name, t.Version, t.Total, 0, 0, t.Status, t.CreatedAt)
		if err != nil {
			log.Printf("insert failed: %v", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "db error"})
			return
		}
		writeJSON(w, http.StatusCreated, t)

	case http.MethodGet:
		rows, err := db.Query(`SELECT id,name,version,total,success,failed,status,created_at FROM tasks ORDER BY created_at`)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "db error"})
			return
		}
		defer rows.Close()
		list := []*Task{}
		for rows.Next() {
			t := &Task{}
			if err := rows.Scan(&t.ID, &t.Name, &t.Version, &t.Total,
				&t.Success, &t.Failed, &t.Status, &t.CreatedAt); err != nil {
				continue
			}
			list = append(list, t)
		}
		writeJSON(w, http.StatusOK, list)

	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
	}
}

func handleTaskByID(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/tasks/")
	parts := strings.Split(path, "/")
	id := parts[0]
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing id"})
		return
	}

	if len(parts) == 2 && parts[1] == "progress" && r.Method == http.MethodPost {
		var in struct {
			Success int `json:"success"`
			Failed  int `json:"failed"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
			return
		}
		_, err := db.Exec(`UPDATE tasks SET success=success+?, failed=failed+? WHERE id=?`,
			in.Success, in.Failed, id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "db error"})
			return
		}
		// 重新计算状态
		_, err = db.Exec(`UPDATE tasks SET status=CASE WHEN status='paused' THEN 'paused' WHEN success+failed>=total THEN 'completed' ELSE 'upgrading' END WHERE id=?`, id)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "db error"})
			return
		}
		getTask(w, id)
		return
	}

	if r.Method == http.MethodGet {
		getTask(w, id)
		return
	}
	writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
}

func getTask(w http.ResponseWriter, id string) {
	t := &Task{}
	err := db.QueryRow(`SELECT id,name,version,total,success,failed,status,created_at FROM tasks WHERE id=?`, id).
		Scan(&t.ID, &t.Name, &t.Version, &t.Total, &t.Success, &t.Failed, &t.Status, &t.CreatedAt)
	if err == sql.ErrNoRows {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "task not found"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "db error"})
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start))
	})
}
