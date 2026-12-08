package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tackish/pigeon-claw/provider"
)

func TestSessionAppendAndHistory(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(50, dir)

	sess := store.GetOrCreate("ch1")
	sess.Append(provider.Message{Role: provider.RoleUser, Content: "hello"})
	sess.Append(provider.Message{Role: provider.RoleAssistant, Content: "hi"})

	history := sess.History()
	if len(history) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(history))
	}
	if history[0].Content != "hello" {
		t.Fatalf("expected 'hello', got '%s'", history[0].Content)
	}
}

func TestSlidingWindow(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(5, dir) // max 5 messages

	sess := store.GetOrCreate("ch2")
	for i := 0; i < 10; i++ {
		sess.Append(provider.Message{Role: provider.RoleUser, Content: "msg"})
	}

	if len(sess.History()) != 5 {
		t.Fatalf("expected 5 messages after truncation, got %d", len(sess.History()))
	}
}

func TestFilePersistence(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(50, dir)

	sess := store.GetOrCreate("ch3")
	sess.Append(provider.Message{Role: provider.RoleUser, Content: "persist me"})
	sess.Append(provider.Message{Role: provider.RoleAssistant, Content: "ok"})

	// Check file exists
	filePath := filepath.Join(dir, "channel_ch3.json")
	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		t.Fatal("session file not created")
	}

	// Load from disk in new store
	store2 := NewStore(50, dir)
	sess2 := store2.GetOrCreate("ch3")
	history := sess2.History()

	if len(history) != 2 {
		t.Fatalf("expected 2 messages after restore, got %d", len(history))
	}
	if history[0].Content != "persist me" {
		t.Fatalf("expected 'persist me', got '%s'", history[0].Content)
	}
}

func TestResetStartsOverButKeepsTheAgentChoice(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(50, dir)

	sess := store.GetOrCreate("ch4")
	sess.Append(provider.Message{Role: provider.RoleUser, Content: "bye"})
	sess.Record(provider.RoleUser, "", "", "bye")
	sess.SetAgentModel("codex-cli", "gpt-6-luna", true)
	sess.SetNativeSession("codex-cli", "thread-1", 1)
	store.Reset("ch4")

	if _, err := os.Stat(filepath.Join(dir, "channel_ch4.log.jsonl")); !os.IsNotExist(err) {
		t.Fatal("conversation log should be removed on reset")
	}

	sess2 := NewStore(50, dir).GetOrCreate("ch4")
	if len(sess2.History()) != 0 || sess2.LastSeq() != 0 {
		t.Fatalf("expected an empty conversation after reset, got %d messages, seq %d", len(sess2.History()), sess2.LastSeq())
	}
	if _, ok := sess2.NativeSession("codex-cli"); ok {
		t.Fatal("native sessions should be dropped on reset")
	}
	if sess2.GetAgent() != "codex-cli" || sess2.ModelFor("codex-cli") != "gpt-6-luna" {
		t.Fatalf("reset should keep the agent and model, got %q / %q", sess2.GetAgent(), sess2.ModelFor("codex-cli"))
	}
}

func TestExportContext(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(50, dir)

	sess := store.GetOrCreate("ch5")
	sess.Append(provider.Message{Role: provider.RoleUser, Content: "what is go?"})
	sess.Append(provider.Message{Role: provider.RoleAssistant, Content: "Go is a programming language"})

	export := sess.ExportContext()
	if export == "" {
		t.Fatal("export is empty")
	}
	if !contains(export, "what is go?") {
		t.Fatal("export missing user message")
	}
	if !contains(export, "Go is a programming language") {
		t.Fatal("export missing assistant message")
	}
	if !contains(export, "continue this conversation") {
		t.Fatal("export missing continuation instruction")
	}
}

func TestActiveProvider(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(50, dir)

	sess := store.GetOrCreate("ch6")
	sess.SetActiveProvider("claude")
	if sess.GetActiveProvider() != "claude" {
		t.Fatal("active provider not set")
	}

	// Persist and restore
	store2 := NewStore(50, dir)
	sess2 := store2.GetOrCreate("ch6")
	if sess2.GetActiveProvider() != "claude" {
		t.Fatal("active provider not restored")
	}
}

func TestNativeSessionsPersistPerAgent(t *testing.T) {
	dir := t.TempDir()
	sess := NewStore(50, dir).GetOrCreate("ch_cli")

	if _, ok := sess.NativeSession("claude-cli"); ok {
		t.Fatal("expected no session initially")
	}
	sess.SetNativeSession("claude-cli", "claude-uuid", 3)
	sess.SetNativeSession("codex-cli", "codex-thread", 5)

	sess2 := NewStore(50, dir).GetOrCreate("ch_cli")
	c, ok := sess2.NativeSession("claude-cli")
	if !ok || c.ID != "claude-uuid" || c.Synced != 3 {
		t.Fatalf("claude session not restored: %+v %v", c, ok)
	}
	x, ok := sess2.NativeSession("codex-cli")
	if !ok || x.ID != "codex-thread" || x.Synced != 5 {
		t.Fatalf("codex session not restored: %+v %v", x, ok)
	}

	sess2.DropNativeSession("codex-cli")
	if _, ok := sess2.NativeSession("codex-cli"); ok {
		t.Fatal("dropped session still present")
	}
	if _, ok := sess2.NativeSession("claude-cli"); !ok {
		t.Fatal("dropping one agent's session must not touch another's")
	}
}

// A channel file from before multi-agent support carries cli_session_id.
// Upgrading must keep resuming that Claude session, not start over.
func TestLegacyCLISessionIDIsMigrated(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"channel_id":"ch_old","messages":[],"active_provider":"claude-cli","cli_session_id":"abc-123-uuid"}`
	if err := os.WriteFile(filepath.Join(dir, "channel_ch_old.json"), []byte(legacy), 0644); err != nil {
		t.Fatal(err)
	}

	sess := NewStore(50, dir).GetOrCreate("ch_old")
	n, ok := sess.NativeSession("claude-cli")
	if !ok || n.ID != "abc-123-uuid" {
		t.Fatalf("legacy session not migrated: %+v %v", n, ok)
	}
	if n.Synced != sess.LastSeq() {
		t.Fatalf("migrated session should be in sync with the (empty) log, synced=%d seq=%d", n.Synced, sess.LastSeq())
	}

	// And the migration sticks after another restart.
	again, ok := NewStore(50, dir).GetOrCreate("ch_old").NativeSession("claude-cli")
	if !ok || again.ID != "abc-123-uuid" {
		t.Fatalf("migration not persisted: %+v %v", again, ok)
	}
}

func TestLogIsNeverTrimmedAndSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	sess := NewStore(5, dir).GetOrCreate("ch_log") // tiny API window

	for i := 0; i < 20; i++ {
		sess.Record(provider.RoleUser, "", "", "q")
		sess.Record(provider.RoleAssistant, "claude-cli", "claude-opus-5-5", "a")
	}

	sess2 := NewStore(5, dir).GetOrCreate("ch_log")
	all := sess2.Between(0, 0)
	if len(all) != 40 || sess2.LastSeq() != 40 {
		t.Fatalf("expected 40 log entries, got %d (seq %d)", len(all), sess2.LastSeq())
	}
	if all[1].Agent != "claude-cli" || all[1].Model != "claude-opus-5-5" {
		t.Fatalf("assistant entry lost its agent/model: %+v", all[1])
	}

	mid := sess2.Between(10, 13)
	if len(mid) != 2 || mid[0].Seq != 11 || mid[1].Seq != 12 {
		t.Fatalf("Between(10,13) = %+v", mid)
	}
	if got := sess2.Between(40, 0); got != nil {
		t.Fatalf("nothing after the last entry, got %+v", got)
	}
}

func TestConcurrentAccess(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(100, dir)
	sess := store.GetOrCreate("ch7")

	done := make(chan bool, 10)
	for i := 0; i < 10; i++ {
		go func() {
			for j := 0; j < 50; j++ {
				sess.Append(provider.Message{Role: provider.RoleUser, Content: "concurrent"})
			}
			done <- true
		}()
	}
	for i := 0; i < 10; i++ {
		<-done
	}

	// Should have exactly 100 (max) due to sliding window
	count := len(sess.History())
	if count != 100 {
		t.Fatalf("expected 100 messages, got %d", count)
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && searchString(s, substr)
}

func searchString(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
