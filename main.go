package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"example.com/go-grid-api/internal/exportsvc"
	"example.com/go-grid-api/internal/httpapi"
	"example.com/go-grid-api/internal/repository"
	"example.com/go-grid-api/internal/storage"
)

func main() {
	port := envOrDefault("PORT", "8080")
	allowedOrigin := os.Getenv("CORS_ORIGIN")
	s3Bucket := envOrDefault("EXPORT_S3_BUCKET", "trial-balance-exports")
	s3LocalDir := envOrDefault("EXPORT_LOCAL_DIR", ".data/s3")

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 1. Metadata, User RBAC & Segment Hierarchies (swap for Postgres pgxpool later)
	metaRepo := repository.NewInMemoryMetadataRepo()
	hierRepo := repository.NewInMemoryHierarchyRepo()
	entities, err := metaRepo.ListEntities(ctx)
	if err != nil {
		log.Fatalf("failed to load entities: %v", err)
	}

	// 2. Multi-cloud DataProvider registry (BigQuery / MaxCompute / Mock)
	mockProvider := repository.NewMockTrialBalanceRepo(entities, hierRepo)
	providers := repository.NewProviderRegistry(mockProvider)

	// 3. S3-compatible ObjectStore (LocalS3Store in dev; AWS S3 / GCS / Alibaba OSS in prod)
	objStore, err := storage.NewLocalS3Store(s3Bucket, s3LocalDir)
	if err != nil {
		log.Fatalf("failed to initialize object store: %v", err)
	}

	// 4. Async Export Worker Pool + Airflow EOD Batch Service + Retention Sweeper
	runRepo := exportsvc.NewInMemoryRunRepo()
	exportService := exportsvc.NewService(metaRepo, providers, runRepo, objStore, 4)
	exportService.Start(ctx)
	defer exportService.Stop()

	// 5. HTTP API & Server
	handler := httpapi.NewHandler(metaRepo, hierRepo, providers, exportService)
	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           httpapi.WithMiddleware(handler.Routes(), allowedOrigin),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		log.Printf("Trial Balance Go API listening on http://localhost:%s (S3 bucket: s3://%s -> %s)", port, s3Bucket, s3LocalDir)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("Shutting down server gracefully...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
