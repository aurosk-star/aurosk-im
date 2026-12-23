package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/aurosk-star/aurosk-im/internal/migrate"
)

func envOr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envIntOr(key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		fmt.Fprintf(os.Stderr, "警告: 环境变量 %s=%q 不是合法整数，已使用默认值 %d\n", key, v, def)
		return def
	}
	return n
}

func main() {
	pgDSN := flag.String("pg-dsn", envOr("IM_MIGRATE_PG_DSN", ""), "源 PostgreSQL DSN")
	mongoURI := flag.String("mongo-uri", envOr("IM_MIGRATE_MONGO_URI", ""), "目标 MongoDB URI")
	mongoDB := flag.String("mongo-db", envOr("IM_MIGRATE_MONGO_DB", "heart_im"), "目标 MongoDB 数据库名")
	appID := flag.String("app-id", envOr("IM_MIGRATE_APP_ID", "heart"), "应用 ID")
	redisAddr := flag.String("redis-addr", envOr("IM_REDIS_ADDR", ""), "源 Redis 地址（可选，用于迁移禁言 TTL）")
	redisPassword := flag.String("redis-password", envOr("IM_REDIS_PASSWORD", ""), "源 Redis 密码")
	redisDB := flag.Int("redis-db", envIntOr("IM_REDIS_DB", 0), "源 Redis DB 编号")
	verifyOnly := flag.Bool("verify-only", false, "只读校验，不写入 MongoDB")
	batchSize := flag.Int("batch-size", envIntOr("IM_MIGRATE_BATCH_SIZE", 1000), "消息流式读取/写入批大小")
	flag.Parse()

	if strings.TrimSpace(*pgDSN) == "" {
		fmt.Fprintln(os.Stderr, "错误: 缺少必需参数 -pg-dsn（或环境变量 IM_MIGRATE_PG_DSN）")
		os.Exit(1)
	}
	if strings.TrimSpace(*mongoURI) == "" {
		fmt.Fprintln(os.Stderr, "错误: 缺少必需参数 -mongo-uri（或环境变量 IM_MIGRATE_MONGO_URI）")
		os.Exit(1)
	}

	opts := migrate.Options{
		PGDSN:         strings.TrimSpace(*pgDSN),
		MongoURI:      strings.TrimSpace(*mongoURI),
		MongoDatabase: strings.TrimSpace(*mongoDB),
		AppID:         strings.TrimSpace(*appID),
		RedisAddr:     strings.TrimSpace(*redisAddr),
		RedisPassword: *redisPassword,
		RedisDB:       *redisDB,
		VerifyOnly:    *verifyOnly,
		BatchSize:     *batchSize,
	}

	report, err := migrate.Run(context.Background(), opts)
	if report != nil {
		fmt.Print(report.String())
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "迁移失败: %v\n", err)
		os.Exit(1)
	}
}
