package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"carthedge/internal/config"
)

// Store saves uploaded files. Driver is env-based: local disk or S3.
type Store interface {
	Save(ctx context.Context, key, contentType string, r io.Reader) (string, error)
	// URL is where a saved key is served from.
	URL(key string) string
	// DeleteFolder removes every file saved under one store's code.
	DeleteFolder(ctx context.Context, code string) error
}

func New(cfg *config.Config) (Store, error) {
	if cfg.StorageDriver == "s3" {
		awsCfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion(cfg.S3Region))
		if err != nil {
			return nil, err
		}
		client := s3.NewFromConfig(awsCfg, func(o *s3.Options) {
			// any S3-compatible store (Cloudflare R2, MinIO) is an endpoint away
			if cfg.S3Endpoint != "" {
				o.BaseEndpoint = aws.String(cfg.S3Endpoint)
				o.UsePathStyle = true
			}
		})
		publicURL := strings.TrimSuffix(cfg.S3PublicURL, "/")
		if publicURL == "" {
			publicURL = fmt.Sprintf("https://%s.s3.%s.amazonaws.com", cfg.S3Bucket, cfg.S3Region)
		}
		return &s3Store{client: client, bucket: cfg.S3Bucket, publicURL: publicURL}, nil
	}
	if err := os.MkdirAll(cfg.UploadDir, 0o755); err != nil {
		return nil, err
	}
	return &localStore{dir: cfg.UploadDir, baseURL: cfg.PublicBaseURL}, nil
}

type localStore struct {
	dir     string
	baseURL string
}

// minFree is left empty on the disk. On one server the database is on it too,
// and a database with no room stops every shop.
const minFree = 2 << 30

// ErrFull means photos can't be taken right now; the text is for the seller.
var ErrFull = errors.New("photos can't be added right now. We are on it: try again later")

func (s *localStore) Save(ctx context.Context, key, contentType string, r io.Reader) (string, error) {
	if free, known := freeBytes(s.dir); known && free < minFree {
		slog.Error("disk almost full: photo refused", "freeMB", free>>20, "dir", s.dir)
		return "", ErrFull
	}
	path := filepath.Join(s.dir, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	// written beside its place and moved in whole: a photo sent again replaces
	// one that buyers may be looking at, and half a photo is worse than none
	f, err := os.CreateTemp(filepath.Dir(path), ".upload-*")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return s.URL(key), nil
}

func (s *localStore) URL(key string) string { return s.baseURL + "/uploads/" + key }

func (s *localStore) DeleteFolder(_ context.Context, code string) error {
	if !filepath.IsLocal(code) || strings.ContainsAny(code, `/\`) || code == "." {
		return fmt.Errorf("not a store folder: %q", code)
	}
	return os.RemoveAll(filepath.Join(s.dir, code))
}

type s3Store struct {
	client    *s3.Client
	bucket    string
	publicURL string // where buyers' browsers fetch the file from
}

func (s *s3Store) Save(ctx context.Context, key, contentType string, r io.Reader) (string, error) {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(s.bucket),
		Key:         aws.String(key),
		Body:        r,
		ContentType: aws.String(contentType),
	})
	if err != nil {
		return "", err
	}
	return s.URL(key), nil
}

func (s *s3Store) URL(key string) string { return s.publicURL + "/" + key }

func (s *s3Store) DeleteFolder(ctx context.Context, code string) error {
	if code == "" {
		return fmt.Errorf("not a store folder: %q", code)
	}
	pages := s3.NewListObjectsV2Paginator(s.client, &s3.ListObjectsV2Input{Bucket: aws.String(s.bucket), Prefix: aws.String(code + "/")})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return err
		}
		for _, o := range page.Contents {
			if _, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.bucket), Key: o.Key}); err != nil {
				return err
			}
		}
	}
	return nil
}
