package feed

import (
	"strings"
	"testing"
)

const dropFixture = `{"cidr":"1.10.16.0/20","sblid":"SBL256894","rir":"apnic"}
{"cidr":"2.56.192.0/22","sblid":"SBL469371","rir":"ripencc"}
{"cidr":"2001:678:254::/48","sblid":"SBL697648","rir":"ripencc"}
{"type":"metadata","timestamp":1785237242,"size":101667,"records":3,"copyright":"(c) 2026 The Spamhaus Project SLU","terms":"https://www.spamhaus.org/drop/terms/"}
`

func TestParseDrop(t *testing.T) {
	items, copyright, err := parseDrop(strings.NewReader(dropFixture))
	if err != nil {
		t.Fatalf("parseDrop: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("parsed %d items, want 3", len(items))
	}
	if items[0].CIDR != "1.10.16.0/20" {
		t.Errorf("first cidr = %q", items[0].CIDR)
	}
	if items[0].Reason["sblid"] != "SBL256894" || items[0].Reason["rir"] != "apnic" {
		t.Errorf("first reason = %v", items[0].Reason)
	}
	if !strings.Contains(copyright, "Spamhaus") {
		t.Errorf("copyright = %q, want the Spamhaus credit", copyright)
	}
}

func TestParseDropRejectsTruncated(t *testing.T) {
	// Metadata announces 3 records but only 2 data lines survived — a
	// truncated download must never be applied as a full snapshot.
	truncated := `{"cidr":"1.10.16.0/20","sblid":"SBL256894","rir":"apnic"}
{"cidr":"2.56.192.0/22","sblid":"SBL469371","rir":"ripencc"}
{"type":"metadata","timestamp":1785237242,"records":3,"copyright":"(c) 2026 The Spamhaus Project SLU"}
`
	if _, _, err := parseDrop(strings.NewReader(truncated)); err == nil {
		t.Error("expected error for record-count mismatch, got nil")
	}
}

func TestParseDropRejectsEmpty(t *testing.T) {
	// An empty document must fail — mistaking it for a snapshot would delist
	// every stored range.
	for name, doc := range map[string]string{
		"empty":         "",
		"metadata only": `{"type":"metadata","timestamp":1785237242,"records":0}` + "\n",
	} {
		if _, _, err := parseDrop(strings.NewReader(doc)); err == nil {
			t.Errorf("%s: expected error, got nil", name)
		}
	}
}

func TestParseDropRequiresMetadata(t *testing.T) {
	// A download cut cleanly at a line boundary yields no scanner error and no
	// bad JSON — the missing metadata record is the only signal, so its
	// absence must fail rather than delist everything after the cut.
	cut := `{"cidr":"1.10.16.0/20","sblid":"SBL256894","rir":"apnic"}
{"cidr":"2.56.192.0/22","sblid":"SBL469371","rir":"ripencc"}
`
	if _, _, err := parseDrop(strings.NewReader(cut)); err == nil {
		t.Error("expected error for a document without the metadata record, got nil")
	}
	// Metadata present but without a record count is equally unverifiable.
	noCount := cut + `{"type":"metadata","timestamp":1785237242,"copyright":"(c) 2026 The Spamhaus Project SLU"}` + "\n"
	if _, _, err := parseDrop(strings.NewReader(noCount)); err == nil {
		t.Error("expected error for metadata without a record count, got nil")
	}
}

func TestParseDropRejectsGarbage(t *testing.T) {
	for name, doc := range map[string]string{
		"malformed json": "not-json\n",
		"missing cidr":   `{"sblid":"SBL1","rir":"apnic"}` + "\n",
	} {
		if _, _, err := parseDrop(strings.NewReader(doc)); err == nil {
			t.Errorf("%s: expected error, got nil", name)
		}
	}
}
