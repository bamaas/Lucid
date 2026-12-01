package scraper

import (
	"fmt"
	"strings"
	"testing"
)

// TestCheckContent_Boundaries pins the exact thresholds in content_check.go
// (ADR-032): checkContent rejects strictly below each rule's cutoff and
// accepts at the cutoff itself.
func TestCheckContent_Boundaries(t *testing.T) {
	t.Run("length: 199 rejected, 200 accepted", func(t *testing.T) {
		short := strings.Repeat("a", minContentChars-1)
		if got := len([]rune(short)); got != minContentChars-1 {
			t.Fatalf("test fixture bug: short body is %d runes, want %d", got, minContentChars-1)
		}
		if err := checkContent(short); err == nil {
			t.Errorf("expected %d runes to be rejected as too short", minContentChars-1)
		}

		atMin := strings.Repeat("a", minContentChars)
		if got := len([]rune(atMin)); got != minContentChars {
			t.Fatalf("test fixture bug: atMin body is %d runes, want %d", got, minContentChars)
		}
		if err := checkContent(atMin); err != nil {
			t.Errorf("expected %d runes to be accepted, got error: %v", minContentChars, err)
		}
	})

	t.Run("block marker: rejected under 2000 chars, accepted at 2000", func(t *testing.T) {
		marker := "complete the captcha"

		short := marker + strings.Repeat("x", blockPageMaxChars-1-len(marker))
		if got := len([]rune(short)); got != blockPageMaxChars-1 {
			t.Fatalf("test fixture bug: short body is %d runes, want %d", got, blockPageMaxChars-1)
		}
		if err := checkContent(short); err == nil {
			t.Error("expected a block marker under the 2000-char cap to be rejected")
		}

		atCap := marker + strings.Repeat("x", blockPageMaxChars-len(marker))
		if got := len([]rune(atCap)); got != blockPageMaxChars {
			t.Fatalf("test fixture bug: atCap body is %d runes, want %d", got, blockPageMaxChars)
		}
		if err := checkContent(atCap); err != nil {
			t.Errorf("expected a block marker at the 2000-char cap to be accepted, got error: %v", err)
		}
	})

	t.Run("script lines: 19 accepted, 20 rejected", func(t *testing.T) {
		codeLine := "const x = someFunction(argumentOne, argumentTwo);"

		nineteen := strings.Repeat(codeLine+"\n", minScriptLines-1)
		if err := checkContent(nineteen); err != nil {
			t.Errorf("expected %d code-like lines to be accepted (below the %d-line minimum), got error: %v",
				minScriptLines-1, minScriptLines, err)
		}

		twenty := strings.Repeat(codeLine+"\n", minScriptLines)
		if err := checkContent(twenty); err == nil {
			t.Errorf("expected %d all-code-like lines to be rejected as script code", minScriptLines)
		}
	})

	t.Run("script ratio: exactly 50% accepted, just over 50% rejected", func(t *testing.T) {
		codeLine := "const x = someFunction(argumentOne, argumentTwo);"
		proseLine := "This continues the article in ordinary prose sentences"

		fiftyPercent := strings.Repeat(codeLine+"\n", 10) + strings.Repeat(proseLine+"\n", 10)
		if err := checkContent(fiftyPercent); err != nil {
			t.Errorf("expected exactly 50%% code-like lines to be accepted, got error: %v", err)
		}

		justOver := strings.Repeat(codeLine+"\n", 11) + strings.Repeat(proseLine+"\n", 9)
		if err := checkContent(justOver); err == nil {
			t.Error("expected just over 50% code-like lines to be rejected as script code")
		}
	})

	t.Run("whitespace collapses far below raw byte length", func(t *testing.T) {
		// 99 one-char words joined by single spaces collapse to 99 + 98 = 197
		// runes (just under minContentChars), but separating each word with
		// 5 raw newlines pushes the uncollapsed byte length well past 400.
		// This pins that checkContent measures the rune count of the
		// collapsed text, not the raw content's length.
		const wordCount = 99
		words := make([]string, wordCount)
		for i := range words {
			words[i] = "a"
		}
		body := strings.Join(words, strings.Repeat("\n", 5))

		collapsed := strings.Join(strings.Fields(body), " ")
		if got := len([]rune(collapsed)); got != 197 {
			t.Fatalf("test fixture bug: collapsed body is %d runes, want 197", got)
		}
		if got := len(body); got <= 400 {
			t.Fatalf("test fixture bug: raw body is %d bytes, want > 400", got)
		}

		if err := checkContent(body); err == nil {
			t.Error("expected a whitespace-collapsed body under 200 runes to be rejected as too short, even though its raw byte length is over 400")
		}
	})

	t.Run("multi-byte runes counted as runes, not bytes", func(t *testing.T) {
		// "é" is 2 bytes in UTF-8, so 150 runes is 300 bytes: over a naive
		// byte-based 200 threshold, but under it when counted correctly in
		// runes. No whitespace, so collapsing has no effect here — this
		// isolates the rune-vs-byte distinction from the collapsing one
		// above.
		body := strings.Repeat("é", 150)
		if got := len([]rune(body)); got != 150 {
			t.Fatalf("test fixture bug: body is %d runes, want 150", got)
		}
		if got := len(body); got != 300 {
			t.Fatalf("test fixture bug: body is %d bytes, want 300", got)
		}

		if err := checkContent(body); err == nil {
			t.Error("expected 150 multi-byte runes (300 bytes) to be rejected as too short")
		}
	})
}

// TestLooksLikeScriptCode_EndingCharacters pins each of the three line-ending
// characters ('}', '{', ';') that looksLikeScriptCode treats as code-like,
// and that trailing whitespace/CR is trimmed before that check runs.
func TestLooksLikeScriptCode_EndingCharacters(t *testing.T) {
	t.Run("lines ending in closing brace are code-like", func(t *testing.T) {
		var lines []string
		for i := 0; i < 25; i++ {
			// Ends in '}' only — never ';' or '{' — so this fixture can
			// only be flagged code-like via the '}' case specifically.
			lines = append(lines, fmt.Sprintf("value%d := doSomethingWithArgs(number%d, text%d)}", i, i, i))
		}
		body := strings.Join(lines, "\n")

		if err := checkContent(body); err == nil {
			t.Error("expected 25 lines ending in '}' to be rejected as script code")
		} else if !strings.Contains(err.Error(), "script code") {
			t.Errorf("expected a script-code rejection, got: %v", err)
		}
	})

	t.Run("lines ending in semicolon plus trailing whitespace or CR are still code-like", func(t *testing.T) {
		var lines []string
		for i := 0; i < 10; i++ {
			// Trailing space after ';' must be trimmed before the
			// last-character check runs.
			lines = append(lines, fmt.Sprintf("doSomethingWithArgs(number%d, text%d); ", i, i))
		}
		for i := 10; i < 20; i++ {
			// Trailing CR after ';' (e.g. from a CRLF source) must also be
			// trimmed before the last-character check runs.
			lines = append(lines, fmt.Sprintf("doSomethingWithArgs(number%d, text%d);\r", i, i))
		}
		body := strings.Join(lines, "\n")

		if err := checkContent(body); err == nil {
			t.Error("expected 20 semicolon-terminated lines with trailing whitespace/CR to be rejected as script code")
		} else if !strings.Contains(err.Error(), "script code") {
			t.Errorf("expected a script-code rejection, got: %v", err)
		}
	})
}

// TestLooksLikeScriptCode_Fences pins fence handling: ~~~ fences hide code
// from the script-code check the same as ``` fences, and a fence that
// opens and closes on the same line (an inline code span, not a fence)
// never toggles fence state (regression for #115 review).
func TestLooksLikeScriptCode_Fences(t *testing.T) {
	codeLine := func(i int) string {
		return fmt.Sprintf("value%d := doSomethingWithArgs(number%d, text%d);", i, i, i)
	}

	t.Run("tilde fence hides code from the check", func(t *testing.T) {
		var b strings.Builder
		b.WriteString(strings.Repeat("This is ordinary prose about a topic. ", 10))
		b.WriteString("\n\n~~~go\n")
		for i := 0; i < 40; i++ {
			b.WriteString(codeLine(i) + "\n")
		}
		b.WriteString("~~~\n")

		if err := checkContent(b.String()); err != nil {
			t.Errorf("expected code inside a ~~~ fence to be ignored, got error: %v", err)
		}
	})

	t.Run("a fence that opens and closes on one line does not toggle fence state", func(t *testing.T) {
		var b strings.Builder
		// A standalone line like "```x```" opens and closes the same fence
		// on one line; it must not be mistaken for a fence-opening line
		// that leaves the rest of the document "inside" a fence.
		b.WriteString("```x```\n\n")
		for i := 0; i < 25; i++ {
			b.WriteString(codeLine(i) + "\n")
		}

		if err := checkContent(b.String()); err == nil {
			t.Error("expected unfenced code after a same-line-closed fence marker to still be rejected as script code")
		} else if !strings.Contains(err.Error(), "script code") {
			t.Errorf("expected a script-code rejection, got: %v", err)
		}
	})

	t.Run("a mismatched fence marker inside a fence does not close it early", func(t *testing.T) {
		// A tutorial showing a nested Markdown example inside a ``` fence
		// legitimately contains a "~~~" line; it must not be mistaken for
		// the closing fence of the outer ``` block, which would expose the
		// remaining code lines to the script-code check as if unfenced.
		var b strings.Builder
		b.WriteString(strings.Repeat("This is ordinary prose about a topic. ", 10))
		b.WriteString("\n\n```md\n")
		// A single, unpaired "~~~" — a paired one would toggle the old
		// on/off flag back to "in fence" by the time the code lines are
		// reached, masking the bug this test exists to catch.
		b.WriteString("~~~\nexample nested fence, not a real close\n")
		for i := 0; i < 25; i++ {
			b.WriteString(codeLine(i) + "\n")
		}
		b.WriteString("```\n")

		if err := checkContent(b.String()); err != nil {
			t.Errorf("expected a ~~~ line inside a ``` fence to stay fenced, got error: %v", err)
		}
	})
}
