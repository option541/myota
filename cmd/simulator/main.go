package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func envInt(k string, d int) int {
	if v := os.Getenv(k); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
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

func main() {
	server := env("SERVER_URL", "http://myota-server-svc")
	vehicles := envInt("VEHICLES", 100)
	concurrency := envInt("CONCURRENCY", 20)
	failRate := envFloat("FAIL_RATE", 0.02)
	window := envInt("REPORT_WINDOW_SECONDS", 20)

	client := &http.Client{Timeout: 5 * time.Second}

	taskID := os.Getenv("TASK_ID")
	if taskID == "" {
		taskID = createTask(client, server, vehicles)
	}
	log.Printf("模拟 %d 台车，任务=%s，失败率=%.2f，上报窗口=%ds",
		vehicles, taskID, failRate, window)

	var ok, bad int64
	var wg sync.WaitGroup
	sem := make(chan struct{}, concurrency)
	start := time.Now()

	for i := 0; i < vehicles; i++ {
		wg.Add(1)
		sem <- struct{}{}
		go func(id int) {
			defer wg.Done()
			defer func() { <-sem }()

			// 模拟车辆在窗口期内随机时间上报
			time.Sleep(time.Duration(rand.Intn(window*1000)) * time.Millisecond)

			success := rand.Float64() >= failRate
			report(client, server, taskID, success)
			if success {
				atomic.AddInt64(&ok, 1)
			} else {
				atomic.AddInt64(&bad, 1)
			}
		}(i)
	}

	wg.Wait()
	log.Printf("完成，耗时 %s：成功=%d 失败=%d",
		time.Since(start).Round(time.Second), ok, bad)
}

func createTask(c *http.Client, server string, total int) string {
	body, _ := json.Marshal(map[string]interface{}{
		"name": "sim", "version": "v2.1.0", "total": total,
	})
	resp, err := c.Post(server+"/api/v1/tasks", "application/json", bytes.NewReader(body))
	if err != nil {
		log.Fatalf("创建任务失败: %v", err)
	}
	defer resp.Body.Close()

	var t struct {
		ID string `json:"id"`
	}
	json.NewDecoder(resp.Body).Decode(&t)
	if t.ID == "" {
		log.Fatal("任务 ID 为空")
	}
	log.Printf("已创建任务: %s", t.ID)
	return t.ID
}

func report(c *http.Client, server, taskID string, success bool) {
	p := map[string]int{"success": 0, "failed": 0}
	if success {
		p["success"] = 1
	} else {
		p["failed"] = 1
	}
	body, _ := json.Marshal(p)
	url := fmt.Sprintf("%s/api/v1/tasks/%s/progress", server, taskID)
	resp, err := c.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		log.Printf("上报失败: %v", err)
		return
	}
	resp.Body.Close()
}
