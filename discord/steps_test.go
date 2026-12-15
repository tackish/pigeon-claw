package discord

import (
	"strings"
	"testing"

	"github.com/tackish/pigeon-claw/provider"
)

func TestStepLogFoldsRuns(t *testing.T) {
	var l stepLog
	l.add(provider.Step{Icon: "🔧", Target: "장터 카메라 설정 찾기"})
	for _, f := range []string{"zo_18_a.png", "zo_18_b.png", "zo_25.png", "zo_phone.png"} {
		l.add(provider.Step{Icon: "📄", Target: f, Verb: "확인"})
	}
	l.add(provider.Step{Icon: "🔧", Target: "사진 찍기"})
	l.add(provider.Step{Icon: "🔧", Target: "사진 찍기"})
	l.add(provider.Step{Icon: "📄", Target: "worker.go", Verb: "확인", Sub: true})

	lines, hidden := l.lines(liveSteps, true)
	want := "🔧 장터 카메라 설정 찾기|📄 zo_18_a.png 외 3개 확인|🔧 사진 찍기 ×2|🧵 📄 worker.go 확인"
	if got := strings.Join(lines, "|"); got != want || hidden != 0 {
		t.Fatalf("live\n got %s (%d hidden)\nwant %s", got, hidden, want)
	}
	// The record under the reply is the agent's own steps.
	if got := strings.Join(l.record(), "|"); got != "🔧 장터 카메라 설정 찾기|📄 zo_18_a.png 외 3개 확인|🔧 사진 찍기 ×2" {
		t.Fatalf("record %s", got)
	}
}

func TestStepRecordKeepsTheLatest(t *testing.T) {
	var l stepLog
	for i := 0; i < keptSteps+3; i++ {
		l.add(provider.Step{Icon: "🔧", Target: strings.Repeat("x", i+1)})
	}
	rec := l.record()
	if len(rec) != keptSteps+1 || rec[0] != "⋯ 앞의 3단계 생략" || rec[len(rec)-1] != "🔧 "+strings.Repeat("x", keptSteps+3) {
		t.Fatalf("record %v", rec)
	}
}

func TestStepLogCutStartsANewPart(t *testing.T) {
	var l stepLog
	l.add(provider.Step{Icon: "📄", Target: "a.go", Verb: "확인"})
	l.cut()
	if got := l.record(); len(got) != 0 {
		t.Fatalf("a cut part still shows: %v", got)
	}
	// A step after the cut does not fold into the part already kept.
	l.add(provider.Step{Icon: "📄", Target: "b.go", Verb: "확인"})
	if got := l.record(); len(got) != 1 || got[0] != "📄 b.go 확인" {
		t.Fatalf("new part: %v", got)
	}
}

func TestStepLogAddsUpLineCounts(t *testing.T) {
	var l stepLog
	l.add(provider.Step{Icon: "✏️", Target: "a.go", Verb: "수정", Added: 3, Removed: 1})
	l.add(provider.Step{Icon: "✏️", Target: "a.go", Verb: "수정", Added: 2})
	l.add(provider.Step{Icon: "✏️", Target: "b.go", Verb: "수정", Removed: 4})
	if got := l.record(); len(got) != 1 || got[0] != "✏️ a.go 외 1개 수정 ×2 (+5 −5)" {
		t.Fatalf("got %v", got)
	}
}

func TestFinishedBackground(t *testing.T) {
	before := []provider.Task{
		{ID: "1", Kind: "shell", Description: "학습 실행", Background: true},
		{ID: "2", Kind: "agent", Description: "버그 고치기", Background: true},
		{ID: "3", Kind: "agent", Description: "앞에서 도는 것"},
		{ID: "4", Kind: "shell", Description: "아직 도는 것", Background: true},
	}
	now := []provider.Task{before[3]}
	var got []string
	for _, s := range finishedBackground(before, now) {
		got = append(got, s.Text(0))
	}
	want := []string{"✅ 백그라운드 명령: 학습 실행 끝남", "✅ 백그라운드 서브에이전트: 버그 고치기 끝남"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q", got)
	}
}
