package ipc

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aur3l14no/tp-ipc-cli/internal/config"
)

func TestMergeRecordingsAndDescribeVideoType(t *testing.T) {
	if got := describeVideoType(26); got != "person" {
		t.Fatalf("describeVideoType(26) = %q, want person", got)
	}

	loc := time.FixedZone("CST", 8*3600)
	base := time.Date(2026, 11, 30, 15, 32, 9, 0, loc).Unix()
	raw := []RecordingSegment{
		{StartUnix: base, EndUnix: base + 20, VideoType: 2, TypeLabel: "motion"},
		{StartUnix: base + 4, EndUnix: base + 20, VideoType: 26, TypeLabel: "person"},
		{StartUnix: base + 20, EndUnix: base + 34, VideoType: 2, TypeLabel: "motion"},
		{StartUnix: base + 22, EndUnix: base + 34, VideoType: 26, TypeLabel: "person"},
		{StartUnix: base + 100, EndUnix: base + 116, VideoType: 2, TypeLabel: "motion"},
	}

	merged := MergeRecordings(raw, loc)
	if len(merged) != 2 {
		t.Fatalf("expected 2 merged segments, got %d: %+v", len(merged), merged)
	}
	if merged[0].DurationSec != 34 || merged[0].TypeLabel != "motion+person" || len(merged[0].Events) != 1 || merged[0].Events[0] != "person" {
		t.Fatalf("unexpected first merged segment: %+v", merged[0])
	}
	if !strings.HasSuffix(merged[0].StartTime, "+08:00") || !strings.HasSuffix(merged[0].EndTime, "+08:00") {
		t.Fatalf("expected +08:00 timestamps, got %s -> %s", merged[0].StartTime, merged[0].EndTime)
	}
	if merged[1].DurationSec != 16 || merged[1].TypeLabel != "motion" || len(merged[1].Events) != 0 {
		t.Fatalf("unexpected second merged segment: %+v", merged[1])
	}

	onlyEvents := MergeRecordings([]RecordingSegment{{StartUnix: base, EndUnix: base + 10, VideoType: 26, TypeLabel: "person"}}, loc)
	if len(onlyEvents) != 1 || onlyEvents[0].TypeLabel != "person" {
		t.Fatalf("expected fallback when only type 26 exists, got %+v", onlyEvents)
	}
}

func TestSnapshotFallbackFromBusySubStream(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake ffmpeg requires unix")
	}

	binDir := t.TempDir()
	logFile := filepath.Join(binDir, "calls.log")
	script := "#!/bin/sh\n" +
		"echo \"$*\" >> \"" + logFile + "\"\n" +
		"case \"$*\" in\n" +
		"  */stream2*) echo 'Error opening input: Invalid data found when processing input' >&2; exit 1 ;;\n" +
		"  */stream1*) printf '\\xff\\xd8\\xff\\xe0FAKEJPEG\\xff\\xd9'; exit 0 ;;\n" +
		"esac\n" +
		"exit 1\n"
	ffPath := filepath.Join(binDir, "ffmpeg")
	if err := os.WriteFile(ffPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	client, err := NewClient(config.Settings{
		Scheme:   "http",
		Host:     "127.0.0.1",
		HTTPPort: 80,
		RTSPPort: 554,
		User:     "admin",
		Password: "secret",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Default sub-stream snap should transparently retry stream1 when stream2 fails
	img, err := client.Snapshot(context.Background(), SnapshotOptions{})
	if err != nil {
		t.Fatalf("expected fallback to stream1 to succeed, got err: %v", err)
	}
	if !strings.Contains(string(img), "FAKEJPEG") {
		t.Fatalf("unexpected fallback JPEG payload: %q", string(img))
	}
	calls, _ := os.ReadFile(logFile)
	if !strings.Contains(string(calls), "/stream2") || !strings.Contains(string(calls), "/stream1") {
		t.Fatalf("expected stream2 then stream1 attempts, got:\n%s", string(calls))
	}

	// Explicit --hq must NOT silently downgrade to stream2 if stream1 fails
	failMainScript := "#!/bin/sh\n" +
		"echo \"$*\" >> \"" + logFile + "\"\n" +
		"case \"$*\" in\n" +
		"  */stream1*) echo 'stream1 failed' >&2; exit 1 ;;\n" +
		"  */stream2*) printf '\\xff\\xd8\\xff\\xe0SUB\\xff\\xd9'; exit 0 ;;\n" +
		"esac\n" +
		"exit 1\n"
	if err := os.WriteFile(ffPath, []byte(failMainScript), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(logFile)
	if _, err := client.Snapshot(context.Background(), SnapshotOptions{HighQuality: true}); err == nil {
		t.Fatal("expected HighQuality snapshot to fail rather than downgrade to stream2")
	}
	calls2, _ := os.ReadFile(logFile)
	if strings.Contains(string(calls2), "/stream2") {
		t.Fatalf("HighQuality snapshot must not attempt stream2, got:\n%s", string(calls2))
	}
}
