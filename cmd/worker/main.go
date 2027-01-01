package main

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"os"

	"files-uploader/config"
	"files-uploader/internal/db"
	"files-uploader/internal/health"
	filesrepository "files-uploader/internal/repository/files"
	fileservice "files-uploader/internal/service/files"
	"files-uploader/internal/storage"
	"files-uploader/pkg/logger"
	"files-uploader/worker/consumer"

	"github.com/redis/go-redis/v9"
)

func main() {
	appConfig, err := config.Load()
	if err != nil {
		log.Panicf("error loading config: %v", err)
	}

	log := logger.NewLogger(appConfig.AppEnv)
	cfg, err := storage.LoadConfig(context.Background(), appConfig.AppEnv, appConfig.BucketConfig)
	if err != nil {
		log.Error("unable to load SDK config", slog.Any("error", err))
		panic(1)
	}

	objStorage, err := storage.NewObjectStorate(context.TODO(), cfg, appConfig.BucketConfig)
	if err != nil {
		log.Error("unable to connect to bucket", slog.Any("error", err))
		panic(1)
	}
	log.Info("connected to bucket")

	db := db.NewDB(appConfig.DatabaseURL)
	repo := filesrepository.NewFilesRepository(db)

	redisClient := redis.NewClient(&redis.Options{Addr: appConfig.RedisAddr})
	stausCmd := redisClient.Ping(context.Background())
	if err := stausCmd.Err(); err != nil {
		log.Error("unable to connect redis", slog.Any("error", err))
	}
	slog.Info("connected to redis")

	fileService := fileservice.NewFileServices(repo, objStorage, appConfig.BucketConfig)
	redisConsumer := consumer.NewConsumer(redisClient, fileService)

	_, stopped, err := startHealthServer(
		fmt.Sprintf(":%d", appConfig.HealthPort),
		[]health.Check{redisConsumer.Alive()},
		health.Dependencies(db.DB, redisClient, objStorage, appConfig.BucketConfig.Bucket),
	)
	if err != nil {
		log.Error("unable to start health server", slog.Int("port", appConfig.HealthPort), slog.Any("error", err))
		os.Exit(1)
	}
	go func() {
		err := <-stopped
		log.Error("health server stopped", slog.Int("port", appConfig.HealthPort), slog.Any("error", err))
		os.Exit(1)
	}()

	if err := redisConsumer.Run(context.Background()); err != nil {
		slog.Error("running worker", slog.Any("error", err))
		panic(1)
	}
}
