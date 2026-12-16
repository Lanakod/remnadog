package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// The two theme previews are snapshots of the same fragments sent by the CLI.
func TestPreviewCatalogMatchesRenderer(t *testing.T) {
	for _, tc := range []struct {
		file   string
		markup bool
		copies int
	}{{"docs/NOTIFICATION_PREVIEW.md", false, 1}, {"docs/NOTIFICATION_PREVIEW.html", true, 2}} {
		data, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := previewNotifications(&out, tc.markup); err != nil {
			t.Fatal(err)
		}
		examples := strings.Split(out.String(), "Пример ")[1:]
		if len(examples) != 20 {
			t.Fatalf("unexpected preview count %d", len(examples))
		}
		for _, sample := range examples {
			id, body, _ := strings.Cut(sample, "\n")
			if bytes.Count(data, []byte(strings.TrimSpace(body))) != tc.copies {
				t.Errorf("%s: stale example %s", tc.file, id)
			}
		}
	}
}
