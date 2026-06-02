package main

import (
	"strings"
	"testing"
)

func TestBuildSystemPrompt(t *testing.T) {
	prompt := buildSystemPrompt("zh", "standard")
	for _, want := range []string{"Chinese", "# 会议纪要", "待办事项", "Do not invent"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q: %s", want, prompt)
		}
	}
}

func TestNormalizeTranscript(t *testing.T) {
	got := normalizeTranscript("  a\r\nb\rc  ")
	if got != "a\nb\nc" {
		t.Fatalf("normalizeTranscript() = %q", got)
	}
}

func TestExtractRTFText(t *testing.T) {
	got := extractRTFText(`{\rtf1\ansi 会议目标\par 策划并完成\par \u36947?\u25945?}`)
	for _, want := range []string{"会议目标", "策划并完成", "道教"} {
		if !strings.Contains(got, want) {
			t.Fatalf("extractRTFText() missing %q: %q", want, got)
		}
	}
}

func TestExtractPlainText(t *testing.T) {
	got, err := extractTextFromFile("meeting.txt", []byte("会议记录"))
	if err != nil {
		t.Fatal(err)
	}
	if got != "会议记录" {
		t.Fatalf("extractTextFromFile() = %q", got)
	}
}

func TestExtractVTTText(t *testing.T) {
	got, err := extractTextFromFile("meeting.vtt", []byte(`WEBVTT

1
00:00:01.000 --> 00:00:03.000
<v 张三>今天讨论项目计划。

2
00:00:04.000 --> 00:00:05.000
李四负责接口文档。`))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"今天讨论项目计划", "李四负责接口文档"} {
		if !strings.Contains(got, want) {
			t.Fatalf("extractTextFromFile(vtt) missing %q: %q", want, got)
		}
	}
	if strings.Contains(got, "-->") || strings.Contains(got, "WEBVTT") {
		t.Fatalf("extractTextFromFile(vtt) kept metadata: %q", got)
	}
}

func TestEstimateMaxTokens(t *testing.T) {
	if got := estimateMaxTokens("hello", "standard"); got != 2202 {
		t.Fatalf("estimateMaxTokens(short) = %d, want 2202", got)
	}

	long := strings.Repeat("会议", 20000)
	if got := estimateMaxTokens(long, "detailed"); got != 12000 {
		t.Fatalf("estimateMaxTokens(long) = %d, want 12000", got)
	}

	if got := retryMaxTokens(9000, "brief"); got != 12000 {
		t.Fatalf("retryMaxTokens(brief) = %d, want 12000", got)
	}
}
