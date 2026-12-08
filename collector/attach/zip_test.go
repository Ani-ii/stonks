package attach

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stonks/announce"
)

func makeZip(t *testing.T, files map[string][]byte) []byte {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, b := range files {
		fw, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		fw.Write(b)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Same layout as NSE's "*_KMP_Doc.zip": a signed PDF letter and the XBRL file.
func TestZipAttachment(t *testing.T) {
	need(t)
	z := makeZip(t, map[string][]byte{
		"CIMG_1_08122026_1.pdf":       read(t, "results.pdf"),
		"CIM_1_WebXMLFile_2026_2.xml": read(t, "agreement.xml"),
		"notes.txt":                   []byte("ignored"),
		"scan.pdf":                    read(t, "blank.pdf"), // no text: skipped, not fatal
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(z) }))
	defer srv.Close()
	text, err := New("").Text(context.Background(), announce.Announcement{AttachmentURL: srv.URL + "/X_KMP_Doc.zip"})
	if err != nil {
		t.Fatal(err)
	}
	xi, pi := strings.Index(text, "[CIM_1_WebXMLFile_2026_2.xml]"), strings.Index(text, "[CIMG_1_08122026_1.pdf]")
	if xi < 0 || pi < 0 || xi > pi {
		t.Fatalf("want XBRL section then PDF section:\n%s", text)
	}
	for _, want := range []string{"Dhampur Bio Organics Limited", "Revenue from operations"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(text, "ignored") {
		t.Error("non PDF/XML files must be skipped")
	}
}

func TestZipLimits(t *testing.T) {
	f := New("")
	big := makeZip(t, map[string][]byte{"huge.xml": bytes.Repeat([]byte("a"), zipMaxFile+1)}) // compresses to a few KB
	if _, err := f.zipText(context.Background(), big); !errors.Is(err, ErrTooLarge) {
		t.Errorf("oversized entry: want ErrTooLarge, got %v", err)
	}
	empty := makeZip(t, map[string][]byte{"readme.txt": []byte("x")})
	if _, err := f.zipText(context.Background(), empty); !errors.Is(err, ErrNoText) {
		t.Errorf("nothing readable: want ErrNoText, got %v", err)
	}
	if _, err := f.zipText(context.Background(), []byte("PK\x03\x04broken")); err == nil {
		t.Error("broken zip must fail")
	}
}
