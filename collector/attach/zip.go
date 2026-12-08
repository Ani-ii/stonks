package attach

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
)

// Limits for ZIP attachments, so a hostile or broken archive cannot exhaust memory (D-102).
const (
	zipMaxFiles = 10
	zipMaxFile  = 15 << 20 // per extracted file
	zipMaxTotal = 30 << 20 // all extracted files
)

// IsZIP reports whether a download is a ZIP archive. NSE links director/KMP change filings to a ZIP that
// holds the SEBI XBRL file and the signed PDF letter (63 of them by 9 Dec 2026, all "*_KMP_Doc.zip").
func IsZIP(b []byte) bool { return bytes.HasPrefix(b, []byte("PK\x03\x04")) }

// zipText extracts every PDF and XBRL file in the archive, XBRL first (the structured summary), each under
// a "[file name]" header. Other files, folders and nested archives are skipped.
func (f *Fetcher) zipText(ctx context.Context, b []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return "", fmt.Errorf("zip: %w", err)
	}
	files := zr.File
	sort.SliceStable(files, func(i, j int) bool { return isXMLName(files[i].Name) && !isXMLName(files[j].Name) })
	var out strings.Builder
	total, seen := 0, 0
	for _, zf := range files {
		if zf.FileInfo().IsDir() || seen == zipMaxFiles {
			continue
		}
		name := strings.ToLower(zf.Name)
		if !strings.HasSuffix(name, ".pdf") && !isXMLName(name) {
			continue
		}
		seen++
		body, err := readZipFile(zf, zipMaxTotal-total)
		if err != nil {
			return "", err
		}
		total += len(body)
		var text string
		switch {
		case bytes.HasPrefix(body, []byte("%PDF")):
			text, err = f.Extract(ctx, body)
		case IsXBRL(body):
			text, err = XBRLToText(body)
		default:
			continue
		}
		if err != nil {
			if errors.Is(err, ErrNoText) {
				continue // e.g. a scanned letter next to a readable XBRL file
			}
			return "", fmt.Errorf("zip %s: %w", path.Base(zf.Name), err)
		}
		if t := strings.TrimSpace(text); t != "" {
			fmt.Fprintf(&out, "[%s]\n%s\n\n", path.Base(zf.Name), t)
		}
	}
	if out.Len() == 0 {
		return "", ErrNoText
	}
	return out.String(), nil
}

func isXMLName(n string) bool { return strings.HasSuffix(strings.ToLower(n), ".xml") }

func readZipFile(zf *zip.File, budget int) ([]byte, error) {
	limit := zipMaxFile
	if budget < limit {
		limit = budget
	}
	if limit <= 0 || zf.UncompressedSize64 > uint64(limit) {
		return nil, ErrTooLarge
	}
	rc, err := zf.Open()
	if err != nil {
		return nil, fmt.Errorf("zip %s: %w", path.Base(zf.Name), err)
	}
	defer rc.Close()
	body, err := io.ReadAll(io.LimitReader(rc, int64(limit)+1)) // the header size can lie
	if err != nil {
		return nil, fmt.Errorf("zip %s: %w", path.Base(zf.Name), err)
	}
	if len(body) > limit {
		return nil, ErrTooLarge
	}
	return body, nil
}
