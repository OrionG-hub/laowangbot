package webdav

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
)

var cloudDriveChunkSize int64 = 80_000_000

type cloudDriveClient struct{ dav *davClient }

func (c cloudDriveClient) test(ctx context.Context) error {
	res, err := c.dav.request(ctx, "OPTIONS", "", nil, "", 0)
	if err != nil {
		return err
	}
	if res.status != 200 && res.status != 204 {
		return fmt.Errorf("WebDAV 分片能力检查失败：HTTP %d；请检查 CDN 放行及人机验证", res.status)
	}
	for _, capability := range strings.Split(res.header.Get("DAV"), ",") {
		if strings.EqualFold(strings.TrimSpace(capability), "sabredav-partialupdate") {
			return nil
		}
	}
	return errors.New("服务端未声明 sabredav-partialupdate，无法使用 HTTP 分片续写")
}

func (c cloudDriveClient) shouldVerify(size int64, verifyMode string) bool {
	switch verifyMode {
	case "on":
		return true
	case "off":
		return false
	default: // "" or "chunked"
		return size > cloudDriveChunkSize
	}
}

func (c cloudDriveClient) upload(ctx context.Context, file, destination string, size int64, digest []byte, verifyMode string, progress func(int64, int64, float64)) (bool, error) {
	multiChunk := size > cloudDriveChunkSize
	if multiChunk {
		if err := c.test(ctx); err != nil {
			return false, err
		}
	}
	verifyContent := c.shouldVerify(size, verifyMode)

	source, err := os.Open(file)
	if err != nil {
		return false, errors.New("无法读取本地临时文件")
	}
	defer source.Close()
	temporary := destination + ".partial-" + uuid.NewString()
	for offset := int64(0); offset < size; {
		length := min(cloudDriveChunkSize, size-offset)
		method := "PATCH"
		headers := map[string]string{
			"Content-Type":   "application/x-sabredav-partialupdate",
			"X-Update-Range": fmt.Sprintf("bytes=%d-%d", offset, offset+length-1),
		}
		if offset == 0 {
			method = "PUT"
			headers = map[string]string{"Content-Type": "application/octet-stream", "If-None-Match": "*"}
		}
		maxAttempts := 1
		if method == "PATCH" {
			maxAttempts = 3
		}
		var res response
		var reqErr error
		for attempt := 0; attempt < maxAttempts; attempt++ {
			if attempt > 0 {
				if err := sleepBackoff(ctx, retryBackoffs[min(attempt-1, len(retryBackoffs)-1)]); err != nil {
					c.dav.cleanupPartial(ctx, temporary)
					return false, err
				}
			}
			var reader io.Reader = io.NewSectionReader(source, offset, length)
			if progress != nil {
				now := time.Now()
				base := offset
				reader = &progressReader{r: reader, total: length, last: now, interval: progressInterval, onProgress: func(sent, _ int64, rate float64) {
					progress(base+sent, size, rate)
				}}
			}
			res, reqErr = c.dav.requestReader(ctx, method, temporary, headers, reader, length)
			if reqErr != nil {
				if ctx.Err() != nil || attempt+1 >= maxAttempts {
					c.dav.cleanupPartial(ctx, temporary)
					return false, reqErr
				}
				continue
			}
			if shouldRetryStatus(res.status) && attempt+1 < maxAttempts {
				continue
			}
			break
		}
		if (method == "PUT" && res.status != 200 && res.status != 201 && res.status != 204) ||
			(method == "PATCH" && res.status != 200 && res.status != 204) {
			note := "未完成文件已保留"
			if c.dav.cleanupPartial(ctx, temporary) {
				note = "临时文件已清理"
			}
			return false, fmt.Errorf("CloudDrive HTTP %s 分片失败：HTTP %d；请检查 CDN 放行、请求上限及续写权限，%s", method, res.status, note)
		}
		offset += length
		if progress != nil && (multiChunk || verifyContent) {
			progress(offset, size, 0)
		}
	}
	if verifyContent {
		if err := c.verifyContent(ctx, temporary, size, digest); err != nil {
			note := "未完成文件已保留"
			if c.dav.cleanupPartial(ctx, temporary) {
				note = "临时文件已清理"
			}
			return false, fmt.Errorf("%w；%s", err, note)
		}
	}
	if err := c.dav.finish(ctx, temporary, destination, size); err != nil {
		return false, err
	}
	return verifyContent, nil
}

func (c cloudDriveClient) verifyContent(ctx context.Context, relative string, size int64, digest []byte) error {
	matches, err := c.dav.contentMatches(ctx, relative, size, digest)
	if err != nil {
		return err
	}
	if !matches {
		return errors.New("远端文件大小或 SHA256 校验失败，不写成功记录")
	}
	return nil
}
