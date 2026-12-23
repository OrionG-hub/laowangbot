package webdav

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
)

// duplicateFileError identifies content already verified by a remote check.
// Text archives can recover a missing local record without uploading again.
type duplicateFileError struct{ path string }

func (e *duplicateFileError) Error() string {
	return fmt.Sprintf("同名文件且 SHA256 相同，拒绝重复上传：%s", path.Base(e.path))
}

type dirListing struct {
	occupied map[string]bool
	sizes    map[string]int64 // -1 when unknown
}

func numberedName(name string, number int) string {
	if number == 0 {
		return name
	}
	ext := path.Ext(name)
	return fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), number, ext)
}

func sameNameSeries(name, original string) bool {
	if name == original {
		return true
	}
	ext := path.Ext(original)
	prefix := strings.TrimSuffix(original, ext) + " ("
	suffix := ")" + ext
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
		return false
	}
	number := strings.TrimSuffix(strings.TrimPrefix(name, prefix), suffix)
	n, err := strconv.Atoi(number)
	return err == nil && n > 0 && strconv.Itoa(n) == number
}

type propfindItem struct {
	href string
	size int64 // -1 if unknown
}

func parsePropfindItems(body []byte) ([]propfindItem, error) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	var items []propfindItem
	var stack []string
	var (
		inResponse    bool
		inPropstat    bool
		curHref       strings.Builder
		curStatus     strings.Builder
		curLength     strings.Builder
		itemHref      string
		itemSize      int64 = -1
		propstatOK    bool
		propstatSize  int64 = -1
		captureTarget string
	)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			local := strings.ToLower(t.Name.Local)
			stack = append(stack, local)
			switch local {
			case "response":
				inResponse = true
				itemHref = ""
				itemSize = -1
			case "propstat":
				if inResponse {
					inPropstat = true
					propstatOK = false
					propstatSize = -1
				}
			case "href":
				if inResponse && !inPropstat {
					curHref.Reset()
					captureTarget = "href"
				}
			case "status":
				if inPropstat {
					curStatus.Reset()
					captureTarget = "status"
				}
			case "getcontentlength":
				if inPropstat {
					curLength.Reset()
					captureTarget = "length"
				}
			}
		case xml.CharData:
			switch captureTarget {
			case "href":
				curHref.Write(t)
			case "status":
				curStatus.Write(t)
			case "length":
				curLength.Write(t)
			}
		case xml.EndElement:
			local := strings.ToLower(t.Name.Local)
			switch local {
			case "href":
				if captureTarget == "href" {
					itemHref = strings.TrimSpace(curHref.String())
					captureTarget = ""
				}
			case "status":
				if captureTarget == "status" {
					s := strings.TrimSpace(curStatus.String())
					propstatOK = strings.Contains(s, " 200")
					captureTarget = ""
				}
			case "getcontentlength":
				if captureTarget == "length" {
					if n, err := strconv.ParseInt(strings.TrimSpace(curLength.String()), 10, 64); err == nil && n >= 0 {
						propstatSize = n
					}
					captureTarget = ""
				}
			case "propstat":
				if inPropstat {
					if propstatOK && propstatSize >= 0 {
						itemSize = propstatSize
					}
					inPropstat = false
				}
			case "response":
				if inResponse {
					items = append(items, propfindItem{href: itemHref, size: itemSize})
					inResponse = false
				}
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	return items, nil
}

func (d *davClient) listDirectory(ctx context.Context, directory string) (*dirListing, error) {
	res, err := d.request(ctx, "PROPFIND", directory+"/", map[string]string{"Depth": "1"}, "", 0)
	if err != nil {
		return nil, err
	}
	if res.status != 207 {
		return nil, fmt.Errorf("同名文件检查失败：HTTP %d；未上传", res.status)
	}
	items, err := parsePropfindItems(res.body)
	if err != nil {
		return nil, errors.New("同名文件检查失败：目录响应无效；未上传")
	}
	base, err := url.Parse(d.url(directory + "/"))
	if err != nil {
		return nil, errors.New("同名文件检查地址无效")
	}
	listing := &dirListing{
		occupied: map[string]bool{},
		sizes:    map[string]int64{},
	}
	basePath := strings.TrimSuffix(base.Path, "/")
	for _, item := range items {
		href, err := url.Parse(item.href)
		if err != nil || item.href == "" {
			return nil, errors.New("同名文件检查失败：目录路径无效；未上传")
		}
		entry := base.ResolveReference(href)
		if entry.Scheme != base.Scheme || entry.Host != base.Host {
			return nil, errors.New("同名文件检查失败：目录地址不一致；未上传")
		}
		itemPath := strings.TrimSuffix(entry.Path, "/")
		if path.Dir(itemPath) == basePath {
			name := path.Base(itemPath)
			listing.occupied[name] = true
			listing.sizes[name] = item.size
		}
	}
	return listing, nil
}

// Read the whole directory so gaps in numbering do not hide duplicates in
// later numbered files. Final MOVE still forbids overwrite if another writer
// takes the selected name while this upload is in progress.
func (d *davClient) destination(ctx context.Context, directory, original string, size int64, digest []byte, target string, records []Record, listing *dirListing) (string, *dirListing, error) {
	if listing == nil {
		var err error
		listing, err = d.listDirectory(ctx, directory)
		if err != nil {
			return "", nil, err
		}
	}
	candidates := map[string]bool{}
	for name := range listing.occupied {
		if sameNameSeries(name, original) {
			candidates[name] = true
		}
	}
	localByName := map[string]Record{}
	// Old prefixed uploads retain their paths. Compare their current remote
	// contents when the record identifies the same original name and directory.
	for _, row := range records {
		if row.Target == target && path.Dir(row.RemotePath) == directory {
			base := path.Base(row.RemotePath)
			localByName[base] = row
			if row.Filename == original && listing.occupied[base] {
				candidates[base] = true
			}
		}
	}
	names := make([]string, 0, len(candidates))
	for name := range candidates {
		names = append(names, name)
	}
	sort.Strings(names)
	hexDigest := hex.EncodeToString(digest)
	for _, name := range names {
		remoteSize, hasSize := listing.sizes[name]
		if hasSize && remoteSize >= 0 && remoteSize != size {
			// Remote size is known to differ; skip downloading the file.
			continue
		}
		if hasSize && remoteSize == size {
			if rec, ok := localByName[name]; ok && rec.Bytes == size && rec.SHA256 != "" {
				if strings.EqualFold(rec.SHA256, hexDigest) {
					return "", listing, &duplicateFileError{path: directory + "/" + name}
				}
				continue
			}
		}
		matches, err := d.contentMatches(ctx, directory+"/"+name, size, digest)
		if err != nil {
			return "", listing, err
		}
		if matches {
			return "", listing, &duplicateFileError{path: directory + "/" + name}
		}
	}
	for number := 0; ; number++ {
		name := numberedName(original, number)
		if !listing.occupied[name] {
			return directory + "/" + name, listing, nil
		}
	}
}
