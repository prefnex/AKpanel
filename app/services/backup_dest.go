package services

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// backupDriver stores archives on one destination. Keys are "<account>/<file>".
type backupDriver interface {
	Put(ctx context.Context, key, localFile string) error
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
	Test(ctx context.Context) error
	Close()
}

func openBackupDriver(d BackupDestination) (backupDriver, error) {
	switch d.Type {
	case "local":
		p := d.Path
		if p == "" {
			p = backupDefaultDir
		}
		return &localDriver{root: p}, nil
	case "s3":
		return newS3Driver(d)
	case "sftp":
		return newSFTPDriver(d)
	}
	return nil, fmt.Errorf("unknown destination type %q", d.Type)
}

func safeKey(key string) (string, error) {
	k := path.Clean("/" + key)[1:]
	if k == "" || strings.Contains(k, "..") {
		return "", fmt.Errorf("invalid archive key")
	}
	return k, nil
}

// ── local ────────────────────────────────────────────────────────────────────

type localDriver struct{ root string }

func (l *localDriver) full(key string) (string, error) {
	k, err := safeKey(key)
	if err != nil {
		return "", err
	}
	return filepath.Join(l.root, filepath.FromSlash(k)), nil
}

// Put hard-links the staged archive when it is on the same filesystem (instant), else copies.
func (l *localDriver) Put(_ context.Context, key, localFile string) error {
	dst, err := l.full(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	_ = os.Chmod(l.root, 0700)
	tmp := dst + ".part"
	_ = os.Remove(tmp)
	if os.Link(localFile, tmp) != nil {
		if err := copyFileTo(localFile, tmp); err != nil {
			_ = os.Remove(tmp)
			return err
		}
	}
	_ = os.Chmod(tmp, 0600)
	return os.Rename(tmp, dst)
}

func (l *localDriver) Open(_ context.Context, key string) (io.ReadCloser, error) {
	p, err := l.full(key)
	if err != nil {
		return nil, err
	}
	return os.Open(p)
}

func (l *localDriver) Delete(_ context.Context, key string) error {
	p, err := l.full(key)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	_ = os.Remove(filepath.Dir(p)) // only succeeds when empty
	return nil
}

func (l *localDriver) Test(_ context.Context) error {
	if err := os.MkdirAll(l.root, 0700); err != nil {
		return err
	}
	f := filepath.Join(l.root, ".akpanel-write-test")
	if err := os.WriteFile(f, []byte("ok"), 0600); err != nil {
		return fmt.Errorf("cannot write to %s: %w", l.root, err)
	}
	return os.Remove(f)
}

func (l *localDriver) Close() {}

func copyFileTo(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// ── S3-compatible ────────────────────────────────────────────────────────────

type s3Driver struct {
	c      *minio.Client
	bucket string
	prefix string
}

func newS3Driver(d BackupDestination) (*s3Driver, error) {
	c, err := minio.New(d.Endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(d.AccessKey, strings.TrimSpace(readBackupSecret(d.ID)), ""),
		Secure: !d.Insecure,
		Region: d.Region,
	})
	if err != nil {
		return nil, err
	}
	return &s3Driver{c: c, bucket: d.Bucket, prefix: d.Prefix}, nil
}

func (s *s3Driver) obj(key string) (string, error) {
	k, err := safeKey(key)
	if err != nil {
		return "", err
	}
	if s.prefix != "" {
		k = s.prefix + "/" + k
	}
	return k, nil
}

// Put uploads with parallel multipart parts (minio-go splits large files automatically).
func (s *s3Driver) Put(ctx context.Context, key, localFile string) error {
	k, err := s.obj(key)
	if err != nil {
		return err
	}
	_, err = s.c.FPutObject(ctx, s.bucket, k, localFile, minio.PutObjectOptions{
		ContentType: "application/zstd",
		NumThreads:  4,
		PartSize:    64 << 20,
	})
	return err
}

func (s *s3Driver) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	k, err := s.obj(key)
	if err != nil {
		return nil, err
	}
	o, err := s.c.GetObject(ctx, s.bucket, k, minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	if _, err := o.Stat(); err != nil {
		o.Close()
		return nil, err
	}
	return o, nil
}

func (s *s3Driver) Delete(ctx context.Context, key string) error {
	k, err := s.obj(key)
	if err != nil {
		return err
	}
	return s.c.RemoveObject(ctx, s.bucket, k, minio.RemoveObjectOptions{})
}

func (s *s3Driver) Test(ctx context.Context) error {
	ok, err := s.c.BucketExists(ctx, s.bucket)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("bucket %q does not exist", s.bucket)
	}
	k, _ := s.obj(".akpanel-write-test")
	if _, err := s.c.PutObject(ctx, s.bucket, k, bytes.NewReader([]byte("ok")), 2, minio.PutObjectOptions{}); err != nil {
		return fmt.Errorf("write test failed: %w", err)
	}
	return s.c.RemoveObject(ctx, s.bucket, k, minio.RemoveObjectOptions{})
}

func (s *s3Driver) Close() {}

// ── SFTP ─────────────────────────────────────────────────────────────────────

type sftpDriver struct {
	conn *ssh.Client
	c    *sftp.Client
	root string
	// SeenHostKey is the server key observed on connect (pinned by the caller on first use).
	SeenHostKey string
}

func newSFTPDriver(d BackupDestination) (*sftpDriver, error) {
	secret := readBackupSecret(d.ID)
	var auth []ssh.AuthMethod
	if d.AuthType == "key" {
		signer, err := ssh.ParsePrivateKey([]byte(secret))
		if err != nil {
			return nil, fmt.Errorf("private key: %w", err)
		}
		auth = []ssh.AuthMethod{ssh.PublicKeys(signer)}
	} else {
		auth = []ssh.AuthMethod{ssh.Password(secret)}
	}
	drv := &sftpDriver{root: d.RemotePath}
	cfg := &ssh.ClientConfig{
		User:    d.Username,
		Auth:    auth,
		Timeout: 20 * time.Second,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			seen := key.Type() + " " + base64.StdEncoding.EncodeToString(key.Marshal())
			drv.SeenHostKey = seen
			if d.HostKey != "" && d.HostKey != seen {
				return fmt.Errorf("the server's host key changed (expected %s) — re-save the destination if this is intended", fingerprint(d.HostKey))
			}
			return nil
		},
	}
	conn, err := ssh.Dial("tcp", net.JoinHostPort(d.Host, strconv.Itoa(d.Port)), cfg)
	if err != nil {
		return nil, err
	}
	c, err := sftp.NewClient(conn, sftp.UseConcurrentWrites(true), sftp.MaxConcurrentRequestsPerFile(64))
	if err != nil {
		conn.Close()
		return nil, err
	}
	drv.conn, drv.c = conn, c
	return drv, nil
}

func fingerprint(hostKey string) string {
	parts := strings.Fields(hostKey)
	if len(parts) != 2 {
		return hostKey
	}
	raw, err := base64.StdEncoding.DecodeString(parts[1])
	if err != nil {
		return hostKey
	}
	pk, err := ssh.ParsePublicKey(raw)
	if err != nil {
		return hostKey
	}
	return ssh.FingerprintSHA256(pk)
}

func (s *sftpDriver) remote(key string) (string, error) {
	k, err := safeKey(key)
	if err != nil {
		return "", err
	}
	return path.Join(s.root, k), nil
}

func (s *sftpDriver) Put(_ context.Context, key, localFile string) error {
	dst, err := s.remote(key)
	if err != nil {
		return err
	}
	if err := s.c.MkdirAll(path.Dir(dst)); err != nil {
		return err
	}
	in, err := os.Open(localFile)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".part"
	out, err := s.c.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := out.ReadFrom(in); err != nil {
		out.Close()
		_ = s.c.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	_ = s.c.Remove(dst)
	return s.c.Rename(tmp, dst)
}

func (s *sftpDriver) Open(_ context.Context, key string) (io.ReadCloser, error) {
	p, err := s.remote(key)
	if err != nil {
		return nil, err
	}
	f, err := s.c.Open(p)
	if err != nil {
		return nil, err
	}
	return &sftpReadCloser{f: f, d: s}, nil
}

// sftpReadCloser closes the SSH connection along with the file.
type sftpReadCloser struct {
	f *sftp.File
	d *sftpDriver
}

func (r *sftpReadCloser) Read(p []byte) (int, error) { return r.f.Read(p) }
func (r *sftpReadCloser) Close() error {
	err := r.f.Close()
	r.d.Close()
	return err
}

func (s *sftpDriver) Delete(_ context.Context, key string) error {
	p, err := s.remote(key)
	if err != nil {
		return err
	}
	if err := s.c.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (s *sftpDriver) Test(_ context.Context) error {
	if err := s.c.MkdirAll(s.root); err != nil {
		return fmt.Errorf("cannot create %s: %w", s.root, err)
	}
	p := path.Join(s.root, ".akpanel-write-test")
	f, err := s.c.Create(p)
	if err != nil {
		return fmt.Errorf("write test failed: %w", err)
	}
	_, _ = f.Write([]byte("ok"))
	f.Close()
	return s.c.Remove(p)
}

func (s *sftpDriver) Close() {
	if s.c != nil {
		s.c.Close()
	}
	if s.conn != nil {
		s.conn.Close()
	}
}

// TestBackupDestination connects and writes/removes a probe file. A first successful SFTP
// connection pins the server's host key.
func TestBackupDestination(id string) error {
	d := findDestination(ListBackupDestinations(), id)
	if d == nil {
		return fmt.Errorf("destination not found")
	}
	drv, err := openBackupDriver(*d)
	if err != nil {
		return err
	}
	defer drv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := drv.Test(ctx); err != nil {
		return err
	}
	if s, ok := drv.(*sftpDriver); ok && d.HostKey == "" && s.SeenHostKey != "" {
		d.HostKey = s.SeenHostKey
		_, _ = SaveBackupDestination(*d, "")
	}
	return nil
}
