package webdav

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

type davClient struct {
	config Config
	http   *http.Client
}
type response struct {
	status int
	header http.Header
	body   []byte
}

var retryBackoffs = []time.Duration{500 * time.Millisecond, 1500 * time.Millisecond}

func shouldRetryStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func retryableMethod(method string) bool {
	switch method {
	case "PROPFIND", "HEAD", "OPTIONS", "MKCOL":
		return true
	default:
		return false
	}
}

func sleepBackoff(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type progressReader struct {
	r          io.Reader
	total      int64
	sent       int64
	lastSent   int64
	last       time.Time
	interval   time.Duration
	onProgress func(sent, total int64, rate float64)
}

func (p *progressReader) Read(buf []byte) (int, error) {
	n, err := p.r.Read(buf)
	if n > 0 {
		p.sent += int64(n)
		interval := p.interval
		if interval <= 0 {
			interval = progressInterval
		}
		now := time.Now()
		if p.onProgress != nil && now.Sub(p.last) >= interval {
			dt := now.Sub(p.last).Seconds()
			var rate float64
			if dt > 0 {
				rate = float64(p.sent-p.lastSent) / dt
			}
			p.last = now
			p.lastSent = p.sent
			p.onProgress(p.sent, p.total, rate)
		}
	}
	return n, err
}

func (d *davClient) url(relative string) string {
	parts := strings.Split(relative, "/")
	escaped := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			escaped = append(escaped, url.PathEscape(part))
		}
	}
	result := d.config.URL + "/" + strings.Join(escaped, "/")
	if relative != "" && strings.HasSuffix(relative, "/") {
		result += "/"
	}
	return result
}
func (d *davClient) request(ctx context.Context, method, relative string, headers map[string]string, file string, bytes int64) (response, error) {
	var reader io.Reader
	var source *os.File
	if file != "" {
		var err error
		source, err = os.Open(file)
		if err != nil {
			return response{}, errors.New("无法读取本地临时文件")
		}
		defer source.Close()
		reader = source
	}
	return d.requestReader(ctx, method, relative, headers, reader, bytes)
}

func (d *davClient) requestReader(ctx context.Context, method, relative string, headers map[string]string, reader io.Reader, size int64) (response, error) {
	maxAttempts := 1
	if reader == nil && retryableMethod(method) {
		maxAttempts = 3
	}
	var lastRes response
	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			if err := sleepBackoff(ctx, retryBackoffs[min(attempt-1, len(retryBackoffs)-1)]); err != nil {
				return response{}, err
			}
		}
		res, err := d.doRequest(ctx, method, relative, headers, reader, size)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil || attempt+1 >= maxAttempts {
				return response{}, err
			}
			continue
		}
		lastRes = res
		if shouldRetryStatus(res.status) && attempt+1 < maxAttempts {
			continue
		}
		return res, nil
	}
	return lastRes, lastErr
}

func (d *davClient) doRequest(ctx context.Context, method, relative string, headers map[string]string, reader io.Reader, size int64) (response, error) {
	deadline := 2 * time.Minute
	// Both write methods stream from disk within the enclosing upload deadline.
	if method == "PUT" || method == "PATCH" {
		deadline = time.Hour
	}
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, d.url(relative), reader)
	if err != nil {
		return response{}, errors.New("WebDAV 请求地址无效")
	}
	req.SetBasicAuth(d.config.Username, d.config.Password)
	req.Header.Set("User-Agent", "Laowangbot-WebDAV/1.0")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if reader != nil {
		req.ContentLength = size
	}
	client := *d.http
	client.Timeout = deadline
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return response{}, ctx.Err()
		}
		return response{}, errors.New("WebDAV 网络请求失败，请检查网络、证书和地址")
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, (2<<20)+1))
	if err != nil {
		return response{}, errors.New("WebDAV 响应读取失败")
	}
	if len(body) > 2<<20 {
		return response{}, errors.New("WebDAV 响应过大")
	}
	return response{res.StatusCode, res.Header, body}, nil
}

func (d *davClient) cleanupPartial(ctx context.Context, temporary string) bool {
	if !strings.Contains(path.Base(temporary), ".partial-") {
		return false
	}
	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	res, err := d.doRequest(cleanCtx, "DELETE", temporary, nil, nil, 0)
	if err != nil {
		return false
	}
	return res.status == http.StatusOK || res.status == http.StatusNoContent || res.status == http.StatusNotFound
}

func hasCollection(raw []byte) bool {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	for {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		if start, ok := tok.(xml.StartElement); ok && start.Name.Local == "collection" && (start.Name.Space == "DAV:" || start.Name.Space == "") {
			return true
		}
	}
}
func (d *davClient) directory(ctx context.Context, relative string) error {
	// Most uploads reuse an existing day directory. Confirm the leaf with one
	// request rather than issuing MKCOL and PROPFIND for every ancestor.
	check, err := d.request(ctx, "PROPFIND", relative+"/", map[string]string{"Depth": "0"}, "", 0)
	if err != nil {
		return err
	}
	if check.status == 207 && hasCollection(check.body) {
		return nil
	}
	// Missing or unconfirmed leaves still use the normal creation checks.
	parts := strings.Split(relative, "/")
	for i := 1; i <= len(parts); i++ {
		dirPath := strings.Join(parts[:i], "/") + "/"
		res, err := d.request(ctx, "MKCOL", dirPath, nil, "", 0)
		if err != nil {
			return err
		}
		if res.status == 201 {
			continue
		}
		if res.status == 405 {
			check, err := d.request(ctx, "PROPFIND", dirPath, map[string]string{"Depth": "0"}, "", 0)
			if err != nil {
				return err
			}
			if check.status == 207 && hasCollection(check.body) {
				continue
			}
		}
		return fmt.Errorf("创建或确认目录失败：HTTP %d", res.status)
	}
	return nil
}
func (d *davClient) upload(ctx context.Context, file, destination string, size int64, progress func(done, total int64, rate float64)) error {
	source, err := os.Open(file)
	if err != nil {
		return errors.New("无法读取本地临时文件")
	}
	defer source.Close()
	var reader io.Reader = source
	if progress != nil {
		now := time.Now()
		reader = &progressReader{r: source, total: size, last: now, interval: progressInterval, onProgress: progress}
	}
	temporary := destination + ".partial-" + uuid.NewString()
	put, err := d.requestReader(ctx, "PUT", temporary, map[string]string{"Content-Type": "application/octet-stream", "If-None-Match": "*"}, reader, size)
	if err != nil {
		d.cleanupPartial(ctx, temporary)
		return err
	}
	if put.status == http.StatusRequestEntityTooLarge {
		note := "远端可能留有 .partial- 文件"
		if d.cleanupPartial(ctx, temporary) {
			note = "临时文件已清理"
		}
		return fmt.Errorf("WebDAV 服务端或中间代理拒绝了上传大小（HTTP 413，%.1f MiB）。请检查上传限制；CloudDrive 可配置 HTTP 分片模式，.dav config limit 0 无法解除服务端限制。%s", float64(size)/(1<<20), note)
	}
	if put.status != 200 && put.status != 201 && put.status != 204 {
		note := "未完成文件以 .partial- 标识"
		if d.cleanupPartial(ctx, temporary) {
			note = "临时文件已清理"
		}
		return fmt.Errorf("上传失败：HTTP %d（%s）", put.status, note)
	}
	return d.finish(ctx, temporary, destination, size)
}

func (d *davClient) uploadBytes(ctx context.Context, data []byte, destination string) error {
	size := int64(len(data))
	temporary := destination + ".partial-" + uuid.NewString()
	put, err := d.requestReader(ctx, "PUT", temporary, map[string]string{"Content-Type": "application/octet-stream", "If-None-Match": "*"}, bytes.NewReader(data), size)
	if err != nil {
		d.cleanupPartial(ctx, temporary)
		return err
	}
	if put.status == http.StatusRequestEntityTooLarge {
		note := "远端可能留有 .partial- 文件"
		if d.cleanupPartial(ctx, temporary) {
			note = "临时文件已清理"
		}
		return fmt.Errorf("WebDAV 服务端或中间代理拒绝了上传大小（HTTP 413，%.1f MiB）。请检查上传限制；CloudDrive 可配置 HTTP 分片模式，.dav config limit 0 无法解除服务端限制。%s", float64(size)/(1<<20), note)
	}
	if put.status != 200 && put.status != 201 && put.status != 204 {
		note := "未完成文件以 .partial- 标识"
		if d.cleanupPartial(ctx, temporary) {
			note = "临时文件已清理"
		}
		return fmt.Errorf("上传失败：HTTP %d（%s）", put.status, note)
	}
	return d.finish(ctx, temporary, destination, size)
}

func (d *davClient) verify(ctx context.Context, targetPath string, size int64) error {
	head, err := d.request(ctx, "HEAD", targetPath, nil, "", 0)
	if err != nil {
		return err
	}
	n, e := strconv.ParseInt(head.header.Get("Content-Length"), 10, 64)
	if head.status != 200 || e != nil || n != size {
		return errors.New("远端文件大小核验失败，不写成功记录")
	}
	return nil
}

func (d *davClient) finish(ctx context.Context, temporary, destination string, size int64) error {
	if err := d.verify(ctx, temporary, size); err != nil {
		if d.cleanupPartial(ctx, temporary) {
			return errors.New("远端文件大小核验失败，不写成功记录；临时文件已清理")
		}
		return errors.New("远端文件大小核验失败，不写成功记录；远端文件已保留")
	}
	moved, err := d.request(ctx, "MOVE", temporary, map[string]string{"Destination": d.url(destination), "Overwrite": "F"}, "", 0)
	if err != nil {
		// Ambiguous network error: MOVE may have succeeded remotely, do NOT delete.
		return err
	}
	if moved.status != 201 && moved.status != 204 {
		note := "临时上传已保留"
		if d.cleanupPartial(ctx, temporary) {
			note = "临时文件已清理"
		}
		return fmt.Errorf("完成归档失败：HTTP %d；不覆盖已有文件，%s", moved.status, note)
	}
	return d.verify(ctx, destination, size)
}

func (d *davClient) contentMatches(ctx context.Context, relative string, size int64, digest []byte) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", d.url(relative), nil)
	if err != nil {
		return false, errors.New("WebDAV 校验地址无效")
	}
	req.SetBasicAuth(d.config.Username, d.config.Password)
	req.Header.Set("User-Agent", "Laowangbot-WebDAV/1.0")
	req.Header.Set("Accept-Encoding", "identity")
	client := *d.http
	client.Timeout = time.Hour
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, errors.New("远端内容校验读取失败，未完成文件已保留")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return false, fmt.Errorf("远端内容校验失败：HTTP %d；未完成文件已保留", res.StatusCode)
	}
	// A known different length cannot match. Do not download and hash an
	// otherwise potentially very large response just to reach the same result.
	if res.ContentLength >= 0 && res.ContentLength != size {
		return false, nil
	}
	hash := sha256.New()
	n, err := io.CopyBuffer(hash, io.LimitReader(res.Body, size+1), make([]byte, 256<<10))
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, errors.New("远端内容校验读取失败，未完成文件已保留")
	}
	return n == size && bytes.Equal(hash.Sum(nil), digest), nil
}
