package storage

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ObjectStore abstracts S3 (AWS), GCS (GCP), and OSS (Alibaba Cloud) object storage.
// In production, swap LocalS3Store for an aws-sdk-go-v2 S3 / GCS / OSS client
// and return short-lived pre-signed download URLs so 3k concurrent users
// download directly from object storage instead of proxying through Go pods.
type ObjectStore interface {
	PutStream(ctx context.Context, key string, contentType string, writeFn func(w io.Writer) error) (fileURI string, sizeBytes int64, err error)
	Open(ctx context.Context, fileURI string) (io.ReadCloser, error)
	Delete(ctx context.Context, fileURI string) error
}

// LocalS3Store emulates an S3 bucket on the local filesystem under baseDir/<bucket>/<key>,
// returning standard s3://<bucket>/<key> URIs for realistic ReportRun metadata.
type LocalS3Store struct {
	bucket  string
	baseDir string
}

func NewLocalS3Store(bucket, baseDir string) (*LocalS3Store, error) {
	if bucket == "" {
		bucket = "trial-balance-exports"
	}
	if err := os.MkdirAll(filepath.Join(baseDir, bucket), 0o755); err != nil {
		return nil, fmt.Errorf("init local s3 store: %w", err)
	}
	return &LocalS3Store{
		bucket:  bucket,
		baseDir: baseDir,
	}, nil
}

func (s *LocalS3Store) PutStream(ctx context.Context, key string, _ string, writeFn func(w io.Writer) error) (string, int64, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	cleanKey, err := sanitizeKey(key)
	if err != nil {
		return "", 0, err
	}

	fullPath := filepath.Join(s.baseDir, s.bucket, filepath.FromSlash(cleanKey))
	if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
		return "", 0, fmt.Errorf("create object dir: %w", err)
	}

	// Write to temp file first, then atomically rename so readers never see partial files.
	tmpPath := fullPath + ".tmp"
	f, err := os.Create(tmpPath)
	if err != nil {
		return "", 0, fmt.Errorf("create temp object: %w", err)
	}

	cw := &countingWriter{w: f}
	bw := bufio.NewWriterSize(cw, 64*1024)

	writeErr := writeFn(bw)
	flushErr := bw.Flush()
	closeErr := f.Close()

	if writeErr != nil {
		_ = os.Remove(tmpPath)
		return "", 0, writeErr
	}
	if flushErr != nil {
		_ = os.Remove(tmpPath)
		return "", 0, flushErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return "", 0, closeErr
	}

	if err := os.Rename(tmpPath, fullPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", 0, fmt.Errorf("commit object: %w", err)
	}

	uri := fmt.Sprintf("s3://%s/%s", s.bucket, cleanKey)
	return uri, cw.n, nil
}

func (s *LocalS3Store) Open(_ context.Context, fileURI string) (io.ReadCloser, error) {
	fullPath, err := s.resolveURI(fileURI)
	if err != nil {
		return nil, err
	}
	return os.Open(fullPath)
}

func (s *LocalS3Store) Delete(_ context.Context, fileURI string) error {
	fullPath, err := s.resolveURI(fileURI)
	if err != nil {
		return err
	}
	err = os.Remove(fullPath)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (s *LocalS3Store) resolveURI(fileURI string) (string, error) {
	prefix := "s3://" + s.bucket + "/"
	if !strings.HasPrefix(fileURI, prefix) {
		return "", fmt.Errorf("unsupported file URI %q", fileURI)
	}
	cleanKey, err := sanitizeKey(strings.TrimPrefix(fileURI, prefix))
	if err != nil {
		return "", err
	}
	return filepath.Join(s.baseDir, s.bucket, filepath.FromSlash(cleanKey)), nil
}

func sanitizeKey(key string) (string, error) {
	clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(key)), "/")
	if clean == "" || clean == "." || strings.HasPrefix(clean, "..") || strings.Contains(clean, "/../") {
		return "", fmt.Errorf("invalid object key %q", key)
	}
	return clean, nil
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
