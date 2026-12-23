//go:build parityblood

package server

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

type housekeepingResult struct {
	side       *side
	status     procStatus
	stderr     string
	transcript []string
	db         []string
	files      []string
}

func seedOldArchiveAndJob(t *testing.T, s *side) (oldArchiveID, oldArchivePath, oldJobID, oldLogPath string, freshArchivePath string) {
	t.Helper()
	oldTime := time.Now().Add(-48 * time.Hour)
	oldTimeMs := oldTime.UnixMilli()

	oldContent := "old archive content\n"
	oldArchiveID = fmt.Sprintf("%x", sha256.Sum256([]byte(oldContent)))
	oldDir := filepath.Join(s.data, "archives", oldArchiveID[:2])
	if err := os.MkdirAll(oldDir, 0o700); err != nil {
		t.Fatalf("mkdir old archive: %v", err)
	}
	oldArchivePath = filepath.Join(oldDir, oldArchiveID+".txt")
	oldMetaPath := filepath.Join(oldDir, oldArchiveID+".meta.json")
	if err := os.WriteFile(oldArchivePath, []byte(oldContent), 0o600); err != nil {
		t.Fatalf("write old archive: %v", err)
	}
	if err := os.WriteFile(oldMetaPath, []byte(`{"id":"`+oldArchiveID+`"}`), 0o600); err != nil {
		t.Fatalf("write old archive meta: %v", err)
	}
	if err := os.Chtimes(oldArchivePath, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes old archive: %v", err)
	}
	if err := os.Chtimes(oldMetaPath, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes old archive meta: %v", err)
	}

	freshContent := "fresh archive content\n"
	freshID := fmt.Sprintf("%x", sha256.Sum256([]byte(freshContent)))
	freshDir := filepath.Join(s.data, "archives", freshID[:2])
	if err := os.MkdirAll(freshDir, 0o700); err != nil {
		t.Fatalf("mkdir fresh archive: %v", err)
	}
	freshArchivePath = filepath.Join(freshDir, freshID+".txt")
	freshMetaPath := filepath.Join(freshDir, freshID+".meta.json")
	if err := os.WriteFile(freshArchivePath, []byte(freshContent), 0o600); err != nil {
		t.Fatalf("write fresh archive: %v", err)
	}
	if err := os.WriteFile(freshMetaPath, []byte(`{"id":"`+freshID+`"}`), 0o600); err != nil {
		t.Fatalf("write fresh archive meta: %v", err)
	}

	jobsDir := filepath.Join(s.data, "jobs")
	if err := os.MkdirAll(jobsDir, 0o700); err != nil {
		t.Fatalf("mkdir jobs: %v", err)
	}
	oldJobID = "joldjob000001"
	oldLogPath = filepath.Join(jobsDir, oldJobID+".log")
	for _, suffix := range []string{".log", ".result.json", ".identity.json"} {
		path := filepath.Join(jobsDir, oldJobID+suffix)
		if err := os.WriteFile(path, []byte("old job artifact\n"), 0o600); err != nil {
			t.Fatalf("write old job artifact: %v", err)
		}
		if err := os.Chtimes(path, oldTime, oldTime); err != nil {
			t.Fatalf("chtimes old job artifact: %v", err)
		}
	}
	runningJobID := "jrunning000001"
	runningLog := filepath.Join(jobsDir, runningJobID+".log")
	if err := os.WriteFile(runningLog, []byte("running job log\n"), 0o600); err != nil {
		t.Fatalf("write running job log: %v", err)
	}
	if err := os.Chtimes(runningLog, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes running job log: %v", err)
	}

	db, err := openSQLite(filepath.Join(s.data, "cave-tools.db"))
	if err != nil {
		t.Fatalf("open fixture db: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO archive_meta (id, command, size_chars, created_at, content_path) VALUES (?, ?, ?, ?, ?)`,
		oldArchiveID, "old archive command", len(oldContent), oldTimeMs, oldArchivePath); err != nil {
		t.Fatalf("insert old archive: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO archive_meta (id, command, size_chars, created_at, content_path) VALUES (?, ?, ?, ?, ?)`,
		freshID, "fresh archive command", len(freshContent), time.Now().Add(-10*time.Minute).UnixMilli(), freshArchivePath); err != nil {
		t.Fatalf("insert fresh archive: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO jobs (job_id, pid, session_id, command, workdir, started_at, ended_at, exit_code, signal, state, log_path) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		oldJobID, 424242, "default", "old job command", s.cwd, oldTimeMs-1000, oldTimeMs, 0, nil, "exited", oldLogPath); err != nil {
		t.Fatalf("insert old job: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO jobs (job_id, pid, session_id, command, workdir, started_at, ended_at, exit_code, signal, state, log_path) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		runningJobID, 424243, "default", "running job command", s.cwd, oldTimeMs-1000, nil, nil, nil, "running", runningLog); err != nil {
		t.Fatalf("insert running job: %v", err)
	}
	return oldArchiveID, oldArchivePath, oldJobID, oldLogPath, freshArchivePath
}

func waitHousekeepingApplied(t *testing.T, s *side, oldArchiveID, oldArchivePath, oldJobID, oldLogPath string) {
	t.Helper()
	oldMetaPath := filepath.Join(filepath.Dir(oldArchivePath), oldArchiveID+".meta.json")
	dbPath := filepath.Join(s.data, "cave-tools.db")
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, archiveErr := os.Stat(oldArchivePath)
		_, metaErr := os.Stat(oldMetaPath)
		_, logErr := os.Stat(oldLogPath)
		var archiveRows, jobRows int64 = 1, 1
		if db, err := openSQLite(dbPath); err == nil {
			_ = db.QueryRow("SELECT COUNT(*) FROM archive_meta WHERE id = ?", oldArchiveID).Scan(&archiveRows)
			_ = db.QueryRow("SELECT COUNT(*) FROM jobs WHERE job_id = ?", oldJobID).Scan(&jobRows)
			_ = db.Close()
		}
		if os.IsNotExist(archiveErr) && os.IsNotExist(metaErr) && os.IsNotExist(logErr) && archiveRows == 0 && jobRows == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s startup housekeeping did not remove old archive/job (archive err=%v meta err=%v log err=%v rows=%d/%d)",
				s.label, archiveErr, metaErr, logErr, archiveRows, jobRows)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func listRelativeFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		out = append(out, rel)
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("walk %s: %v", root, err)
	}
	sort.Strings(out)
	return out
}

func runHousekeepingSide(t *testing.T, label, binary string) housekeepingResult {
	t.Helper()
	s := newSide(t, label, binary)

	// First start creates the shared SQLite schema without any old rows.
	first := startServer(t, s, []string{"mcp"}, nil)
	_ = first.initialize(t)
	_ = first.closeStdin()
	_ = first.waitExit(t, 5*time.Second)

	oldArchiveID, oldArchivePath, oldJobID, oldLogPath, freshArchivePath := seedOldArchiveAndJob(t, s)
	freshArchiveID := filepath.Base(freshArchivePath)
	freshArchiveID = freshArchiveID[:len(freshArchiveID)-len(".txt")]

	second := startServer(t, s, []string{"mcp"}, nil)
	var transcript []string
	transcript = append(transcript, second.initialize(t))
	waitHousekeepingApplied(t, s, oldArchiveID, oldArchivePath, oldJobID, oldLogPath)

	// Fresh archive and running job survive startup housekeeping.
	if _, err := os.Stat(freshArchivePath); err != nil {
		t.Fatalf("%s fresh archive was removed: %v", label, err)
	}
	dbPath := filepath.Join(s.data, "cave-tools.db")
	var freshRows, runningRows int64
	db, err := openSQLite(dbPath)
	if err != nil {
		t.Fatalf("%s open db: %v", label, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM archive_meta WHERE id = ?", freshArchiveID).Scan(&freshRows); err != nil {
		t.Fatalf("%s fresh archive row: %v", label, err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM jobs WHERE job_id = ?", "jrunning000001").Scan(&runningRows); err != nil {
		t.Fatalf("%s running job row: %v", label, err)
	}
	_ = db.Close()
	if freshRows != 1 || runningRows != 1 {
		t.Fatalf("%s retention failed: fresh archives=%d running jobs=%d", label, freshRows, runningRows)
	}
	if _, err := os.Stat(filepath.Join(s.data, "jobs", "jrunning000001.log")); err != nil {
		t.Fatalf("%s running job log was removed: %v", label, err)
	}

	_ = second.closeStdin()
	status := second.waitExit(t, 5*time.Second)
	transcript = append(transcript, second.allLines()...)
	files := append(listRelativeFiles(t, filepath.Join(s.data, "archives")), []string{"--jobs--"}...)
	files = append(files, listRelativeFiles(t, filepath.Join(s.data, "jobs"))...)
	return housekeepingResult{
		side: s, status: status, stderr: second.stderr(), transcript: transcript,
		db: snapshotDB(t, s), files: files,
	}
}

func TestStartupHousekeepingParity(t *testing.T) {
	goRes := runHousekeepingSide(t, "go", goBin)
	bloodRes := runHousekeepingSide(t, "blood", bloodBin)
	compareStatus(t, "status", goRes.status, bloodRes.status)
	compareText(t, "stderr", goRes.side, bloodRes.side, goRes.stderr, bloodRes.stderr)
	compareStringSlices(t, "stdout", goRes.side, bloodRes.side, goRes.transcript, bloodRes.transcript)
	compareStringSlices(t, "database", goRes.side, bloodRes.side, goRes.db, bloodRes.db)
	compareStringSlices(t, "remaining archive/job files", goRes.side, bloodRes.side, goRes.files, bloodRes.files)
}
