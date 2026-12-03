package main

import (
	"fmt"
	"net/http"
	"time"
)

// 监控端点必须比被监控的系统活得更久
// 所以：无论数据库通不通，都要返回 200 和有效的指标
func handleMetrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")

	// ① 数据库连通性：这是最重要的指标，必须永远输出
	dbUp := 0
	if err := db.Ping(); err == nil {
		dbUp = 1
	}
	fmt.Fprintf(w, "# HELP myota_db_up 数据库连通性（1=正常 0=异常）\n")
	fmt.Fprintf(w, "# TYPE myota_db_up gauge\n")
	fmt.Fprintf(w, "myota_db_up %d\n", dbUp)

	// ② 任务状态分布：查不到就跳过，不让整个端点失败
	if rows, err := db.Query(`SELECT status, COUNT(*) FROM tasks GROUP BY status`); err == nil {
		fmt.Fprintf(w, "# HELP myota_tasks_total 任务总数（按状态分组）\n")
		fmt.Fprintf(w, "# TYPE myota_tasks_total gauge\n")
		for rows.Next() {
			var status string
			var cnt int
			if err := rows.Scan(&status, &cnt); err == nil {
				fmt.Fprintf(w, "myota_tasks_total{status=%q} %d\n", status, cnt)
			}
		}
		rows.Close()
	}

	// ③ 累计上报数：同样容错
	var ok, bad int
	if err := db.QueryRow(`SELECT COALESCE(SUM(success),0), COALESCE(SUM(failed),0) FROM tasks`).Scan(&ok, &bad); err == nil {
		fmt.Fprintf(w, "# HELP myota_reports_total 累计上报数\n")
		fmt.Fprintf(w, "# TYPE myota_reports_total counter\n")
		fmt.Fprintf(w, "myota_reports_total{result=\"success\"} %d\n", ok)
		fmt.Fprintf(w, "myota_reports_total{result=\"failed\"} %d\n", bad)
	}

	// ④ 运行时长
	fmt.Fprintf(w, "# HELP myota_uptime_seconds 服务运行时长\n")
	fmt.Fprintf(w, "# TYPE myota_uptime_seconds gauge\n")
	fmt.Fprintf(w, "myota_uptime_seconds %.0f\n", time.Since(startTime).Seconds())
}
