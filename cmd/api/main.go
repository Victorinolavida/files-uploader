package main

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"text/template"
	"time"

	"files-uploader/config"
	"files-uploader/internal/db"
	"files-uploader/internal/events"
	"files-uploader/internal/health"
	appRouter "files-uploader/internal/http/files"
	"files-uploader/internal/http/middleware"
	"files-uploader/internal/http/users"
	"files-uploader/internal/jwt"
	filesrepository "files-uploader/internal/repository/files"
	userrepository "files-uploader/internal/repository/users"
	fileservice "files-uploader/internal/service/files"
	usersservice "files-uploader/internal/service/users"
	"files-uploader/internal/storage"
	"files-uploader/pkg/logger"

	"github.com/redis/go-redis/v9"
)

func render(w http.ResponseWriter, data any) {
	tpl := template.Must(template.ParseFiles(
		"views/layouts/base.html",
	))
	if err := tpl.ExecuteTemplate(w, "base", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func renderAuth(w http.ResponseWriter, page string, data any) {
	tpl := template.Must(template.ParseFiles(
		"views/layouts/auth.html",
		"views/auth/"+page+".html",
	))
	if err := tpl.ExecuteTemplate(w, "auth", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// newMux has all the routes of the API. ready are the checks for /healthz.
func newMux(files, users http.Handler, ready []health.Check) *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("/", files)
	mux.Handle("/users/", http.StripPrefix("/users", users))

	mux.HandleFunc("GET /login", func(w http.ResponseWriter, _ *http.Request) {
		renderAuth(w, "login", map[string]any{"Year": time.Now().Year()})
	})
	mux.HandleFunc("GET /register", func(w http.ResponseWriter, _ *http.Request) {
		renderAuth(w, "register", map[string]any{"Year": time.Now().Year()})
	})

	// No live checks: a restart does not fix Redis, MinIO or the database.
	health.Register(mux, nil, ready)
	return mux
}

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
		os.Exit(1)
	}

	db := db.NewDB(appConfig.DatabaseURL)
	repo := filesrepository.NewFilesRepository(db)
	userRepo := userrepository.NewUserRepo(db)

	redisClient := redis.NewClient(&redis.Options{Addr: appConfig.RedisAddr})
	if err := redisClient.Ping(context.Background()).Err(); err != nil {
		log.Error("unable to connect redis", slog.Any("error", err))
	}
	hub := events.NewHub(redisClient)
	go func() {
		if err := hub.Run(context.Background()); err != nil {
			log.Error("upload events hub stopped", slog.Any("error", err))
		}
	}()

	fileService := fileservice.NewFileServices(repo, objStorage, appConfig.BucketConfig)
	tokenService, err := jwt.NewService(appConfig.TokenConfig)
	if err != nil {
		log.Error("unable to create new jwt service", slog.Any("error", err))
		os.Exit(1)
	}
	userService := usersservice.NewUserService(userRepo, tokenService)
	protect := middleware.Protect(tokenService, appConfig.CookieConfig)
	pageAuth := middleware.RequirePageAuth(tokenService, appConfig.CookieConfig.Name, "/register")
	handler := appRouter.NewRouter(render, fileService, hub, appConfig.CookieConfig.CSRFName, protect, pageAuth)
	userHandler := users.NewRouter(render, userService, appConfig.CookieConfig, protect)
	ready := health.Dependencies(db.DB, redisClient, objStorage, appConfig.BucketConfig.Bucket)
	mux := newMux(handler, userHandler, ready)

	log.Info("starting server", slog.Int("port", appConfig.Port))
	if err := http.ListenAndServe(fmt.Sprintf(":%d", appConfig.Port), mux); err != nil {
		log.Error("error starting server", slog.Any("error", err))
		panic(1)
	}
}
