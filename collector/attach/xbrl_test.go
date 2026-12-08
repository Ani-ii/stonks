package attach

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"stonks/announce"
)

// Real NSE files from 8 Dec 2026 (Axis Bank ESOP allotment, Dhampur Bio JV agreement).
func TestXBRLToText(t *testing.T) {
	text, err := XBRLToText(read(t, "allotment.xml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Name of the company: Axis Bank Limited",
		"Type of event: Allotment of Securities",
		"Type of issuance for allotment of securities: ESOP/ESPS",
		"Number of shares paid up post allotment of securities: 3115969926",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "MainI") || strings.Contains(text, "iso4217") {
		t.Errorf("contexts/units must be skipped:\n%s", text)
	}

	text, err = XBRLToText(read(t, "agreement.xml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Type of agreement: Joint venture agreements", "Details of execution of agreement: Joint Venture Agreement", "[parties of the agreement 1]"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if _, err := XBRLToText([]byte(`<?xml version="1.0"?><xbrli:xbrl xmlns:xbrli="x"></xbrli:xbrl>`)); !errors.Is(err, ErrNoText) {
		t.Errorf("empty instance: want ErrNoText, got %v", err)
	}
}

func TestLabel(t *testing.T) {
	for in, want := range map[string]string{
		"NameOfTheCompany":                  "Name of the company",
		"ISIN":                              "ISIN",
		"WhetherAnyDisclosureAsPerSEBILODR": "Whether any disclosure as per SEBILODR", // acronym runs stay joined
		"NSESymbol":                         "NSE symbol",
	} {
		if got := label(in); got != want {
			t.Errorf("label(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTextFromXBRLAttachment(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(read(t, "agreement.xml")) }))
	defer srv.Close()
	f := New("")
	f.Extract = func(context.Context, []byte) (string, error) {
		t.Fatal("pdftotext must not run for XBRL")
		return "", nil
	}
	text, err := f.Text(context.Background(), announce.Announcement{AttachmentURL: srv.URL + "/x.xml"})
	if err != nil || !strings.Contains(text, "Dhampur Bio Organics Limited") {
		t.Fatalf("err=%v text=%q", err, text)
	}
}
