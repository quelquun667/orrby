package api

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/checkup"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/storage"
)

// A test object kept in a versioned bucket (the keys may not delete a
// version) is no failure, and a WARN line says so, without the keys.
func TestS3TestObjectKeptWarns(t *testing.T) {
	var buf bytes.Buffer
	s := &Server{logger: slog.New(slog.NewTextHandler(&buf, nil))}
	for _, kept := range []bool{false, true} {
		buf.Reset()
		s.checker = checkup.Checker{TestS3: func(context.Context, storage.S3Config) storage.S3TestReport {
			return storage.S3TestReport{TestObjectKept: kept}
		}}
		cfg := storage.S3Config{Bucket: "corserv-b", AccessKey: secrets.NewValue("CORSERVACCESS"), SecretKey: secrets.NewValue("corserv-secret-value")}
		s.runS3Test(t.Context(), cfg)
		out := buf.String()
		if got := strings.Contains(out, "level=WARN") && strings.Contains(out, "test object stays"); got != kept {
			t.Errorf("kept=%v: log %q", kept, out)
		}
		if strings.Contains(out, "CORSERVACCESS") || strings.Contains(out, "corserv-secret-value") {
			t.Errorf("the log holds a key: %q", out)
		}
	}
}
