package source

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRemotePDFParserAndRouterFinishPDF(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			Filename      string `json:"filename"`
			ContentBase64 string `json:"content_base64"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(PDFParseResult{
			Markdown:   "# Antibody Datasheet\n\nDilution: 1:500",
			Engine:     "mistral-ocr",
			Pages:      2,
			Confidence: 0.98,
		})
	}))
	defer srv.Close()

	parser := &RemotePDFParser{
		Endpoint:    srv.URL,
		BearerToken: "test-tok",
		Engine:      "mistral-ocr",
	}
	r := &Router{
		Config: RouterConfig{
			PDFParser: parser,
		},
	}
	rec := &SourceRecord{}
	out, err := r.finishPDF(context.Background(), rec, []byte("%PDF-1.4\n%binary"), "asset://anti-cd31.pdf", ReadOptions{})
	if err != nil {
		t.Fatalf("finishPDF: %v", err)
	}
	if !strings.Contains(out.FullText, "Dilution: 1:500") {
		t.Fatalf("expected parsed markdown in FullText, got %q", out.FullText)
	}
	if out.Metadata.Extra["pdf_extraction"] != "mistral-ocr" {
		t.Fatalf("expected pdf_extraction=mistral-ocr, got %v", out.Metadata.Extra["pdf_extraction"])
	}

	// Fallback when remote parser fails
	rFail := &Router{
		Config: RouterConfig{
			PDFParser: &RemotePDFParser{Endpoint: srv.URL, BearerToken: "wrong"},
		},
	}
	outFail, err := rFail.finishPDF(context.Background(), &SourceRecord{}, []byte("%PDF-1.4\n%binary"), "asset://x.pdf", ReadOptions{})
	if err != nil {
		t.Fatalf("finishPDF fallback: %v", err)
	}
	if !strings.Contains(outFail.FullText, "PDF binary") {
		t.Fatalf("expected binary placeholder fallback, got %q", outFail.FullText)
	}
}
