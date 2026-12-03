package main

import (
	"database/sql"
	"log"
	"os"
	"strconv"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func envFloat(k string, d float64) float64 {
	if v := os.Getenv(k); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	}
	return d
}

type progress struct {
	total, success, failed int
	status                 string
}

func main() {
	dsn := env("MYSQL_DSN", "root:CHANGE_ME@tcp(mysql-0.mysql:3306)/myota?parseTime=true")
	taskID := os.Getenv("TASK_ID")
	maxRate := envFloat("MAX_FAIL_RATE", 0.05)
	batches := []int{10, 30, 50, 100}

	if taskID == "" {
		log.Fatal("必须设置 TASK_ID")
	}

	db, err := sql.Open("mysql", dsn)
	if err != nil {
		log.Fatal(err)
	}
	for i := 0; i < 30; i++ {
		if db.Ping() == nil {
			break
		}
		time.Sleep(2 * time.Second)
	}
	log.Printf("控制器启动，监控任务 %s，失败率阈值 %.0f%%", taskID, maxRate*100)

	for _, target := range batches {
		var done, ok, bad int
		for {
			p := read(db, taskID)
			done, ok, bad = p.success+p.failed, p.success, p.failed
			if p.total == 0 {
				p.total = 1
			}
			pct := done * 100 / p.total
			if pct >= target || done >= p.total {
				break
			}
			log.Printf("批次 %d%%：当前 %d%%（%d/%d）", target, pct, done, p.total)
			time.Sleep(2 * time.Second)
		}

		rate := 0.0
		if done > 0 {
			rate = float64(bad) / float64(done)
		}
		log.Printf("=== 批次 %d%% 完成：done=%d success=%d failed=%d 失败率=%.1f%% ===",
			target, done, ok, bad, rate*100)

		if rate > maxRate {
			log.Printf("!!! 失败率超阈值，触发熔断，暂停发布")
			setStatus(db, taskID, "paused")
			return
		}
		log.Printf("批次 %d%% 通过，进入下一批", target)
	}

	log.Printf("所有批次完成，发布成功")
	setStatus(db, taskID, "completed")
}

func read(db *sql.DB, id string) progress {
	var p progress
	err := db.QueryRow("SELECT total,success,failed,status FROM tasks WHERE id=?", id).
		Scan(&p.total, &p.success, &p.failed, &p.status)
	if err != nil {
		log.Printf("查询失败: %v", err)
	}
	return p
}

func setStatus(db *sql.DB, id, s string) {
	if _, err := db.Exec("UPDATE tasks SET status=? WHERE id=?", s, id); err != nil {
		log.Printf("更新状态失败: %v", err)
	} else {
		log.Printf("任务状态已更新为: %s", s)
	}
}
