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
