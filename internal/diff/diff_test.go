package diff

import (
	"math/rand"
	"strings"
	"testing"
	"time"
)

// render writes a result in a compact form: " a", "-b", "+c".
func render(r *Result) string {
	var sb strings.Builder
	for _, l := range r.Lines {
		sb.WriteByte(" -+"[l.Op])
		sb.WriteString(l.Text)
		if l.CR {
			sb.WriteString(`\r`)
		}
		if l.NoNewline {
			sb.WriteString(`\`)
		}
		sb.WriteByte('|')
	}
	return sb.String()
}

// rebuild reconstructs both texts from a result.
func rebuild(r *Result) (oldText, newText string) {
	var o, n strings.Builder
	for _, l := range r.Lines {
		s := l.Text
		if l.CR {
			s += "\r"
		}
		if !l.NoNewline {
			s += "\n"
		}
		if l.Op != Insert {
			o.WriteString(s)
		}
		if l.Op != Delete {
			n.WriteString(s)
		}
	}
	return o.String(), n.String()
}

// checkNumbers verifies that line numbers count up without gaps.
func checkNumbers(t *testing.T, r *Result) {
	t.Helper()
	oldNo, newNo := 0, 0
	for i, l := range r.Lines {
		if l.Op != Insert {
			oldNo++
			if l.OldNo != oldNo {
				t.Fatalf("line %d: old number %d, want %d", i, l.OldNo, oldNo)
			}
		} else if l.OldNo != 0 {
			t.Fatalf("line %d: inserted line has old number %d", i, l.OldNo)
		}
		if l.Op != Delete {
			newNo++
			if l.NewNo != newNo {
				t.Fatalf("line %d: new number %d, want %d", i, l.NewNo, newNo)
			}
		} else if l.NewNo != 0 {
			t.Fatalf("line %d: deleted line has new number %d", i, l.NewNo)
		}
	}
}

func TestCompareCases(t *testing.T) {
	cases := []struct {
		name, a, b, want string
		added, removed   int
	}{
		{"both empty", "", "", "", 0, 0},
		{"identical", "a\nb\n", "a\nb\n", " a| b|", 0, 0},
		{"from empty", "", "a\nb\n", "+a|+b|", 2, 0},
		{"to empty", "a\nb\n", "", "-a|-b|", 0, 2},
		{"all changed", "a\nb\n", "c\nd\n", "-a|-b|+c|+d|", 2, 2},
		{"insert middle", "a\nc\n", "a\nb\nc\n", " a|+b| c|", 1, 0},
		{"delete middle", "a\nb\nc\n", "a\nc\n", " a|-b| c|", 0, 1},
		{"replace middle", "a\nb\nc\n", "a\nx\nc\n", " a|-b|+x| c|", 1, 1},
		{"blank lines", "\n\n", "\n", " |-|", 0, 1},
		{"newline added at end", "a\nb", "a\nb\n", ` a|-b\|+b|`, 1, 1},
		{"newline removed at end", "a\n", "a", `-a|+a\|`, 1, 1},
		{"no newline either side", "a\nb", "a\nc", ` a|-b\|+c\|`, 1, 1},
		{"crlf unchanged", "a\r\nb\r\n", "a\r\nc\r\n", ` a\r|-b\r|+c\r|`, 1, 1},
		{"crlf to lf", "a\r\nb\r\n", "a\nb\n", `-a\r|-b\r|+a|+b|`, 2, 2},
		{"lone cr kept in text", "a\rb\n", "a\rb\n", " a\rb|", 0, 0},
		{"unicode", "héllo\n世界\n", "héllo\n世界!\n🙂\n", " héllo|-世界|+世界!|+🙂|", 2, 1},
		{"html is just text", "<b>\n", "<script>\n", "-<b>|+<script>|", 1, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Compare(c.a, c.b)
			if got := render(r); got != c.want {
				t.Errorf("diff = %q, want %q", got, c.want)
			}
			if r.Added != c.added || r.Removed != c.removed {
				t.Errorf("+%d -%d, want +%d -%d", r.Added, r.Removed, c.added, c.removed)
			}
			if o, n := rebuild(r); o != c.a || n != c.b {
				t.Errorf("rebuilt %q / %q", o, n)
			}
			checkNumbers(t, r)
			if r.Changed() != (c.a != c.b) {
				t.Errorf("Changed() = %v", r.Changed())
			}
		})
	}
}

func TestOnlyLineEndings(t *testing.T) {
	if r := Compare("a\r\nb\r\n", "a\nb\n"); !r.OnlyLineEndings {
		t.Error("CRLF to LF should be reported as a line ending change")
	}
	if r := Compare("a\r\nb\r\n", "a\nc\n"); r.OnlyLineEndings {
		t.Error("content change reported as line endings only")
	}
	if r := Compare("a\n", "a\n"); r.OnlyLineEndings {
		t.Error("identical texts have no line ending change")
	}
}

func TestCountLines(t *testing.T) {
	for s, want := range map[string]int{"": 0, "a": 1, "a\n": 1, "a\nb": 2, "\n\n": 2, "a\r\nb\r\n": 2} {
		if got := CountLines(s); got != want {
			t.Errorf("CountLines(%q) = %d, want %d", s, got, want)
		}
		if got := len(split(s)); got != CountLines(s) {
			t.Errorf("split(%q) has %d lines, CountLines says %d", s, got, CountLines(s))
		}
	}
}

// lcs returns the length of the longest common subsequence of two line
// lists by dynamic programming, as a reference for minimality.
func lcs(a, b []string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			switch {
			case a[i-1] == b[j-1]:
				cur[j] = prev[j-1] + 1
			case prev[j] >= cur[j-1]:
				cur[j] = prev[j]
			default:
				cur[j] = cur[j-1]
			}
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

func randomText(rng *rand.Rand, maxLines int, alphabet string) (string, []string) {
	n := rng.Intn(maxLines + 1)
	lines := make([]string, n)
	for i := range lines {
		lines[i] = string(alphabet[rng.Intn(len(alphabet))])
	}
	if n == 0 {
		return "", nil
	}
	return strings.Join(lines, "\n") + "\n", lines
}

// Random inputs must round-trip and produce a minimal edit script.
func TestCompareIsCorrectAndMinimal(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 3000; i++ {
		alphabet := []string{"ab", "abc", "abcdefgh"}[i%3]
		a, al := randomText(rng, 30, alphabet)
		b, bl := randomText(rng, 30, alphabet)
		r := Compare(a, b)
		if o, n := rebuild(r); o != a || n != b {
			t.Fatalf("case %d: %q -> %q rebuilt as %q -> %q", i, a, b, o, n)
		}
		checkNumbers(t, r)
		want := len(al) + len(bl) - 2*lcs(al, bl)
		if got := r.Added + r.Removed; got != want {
			t.Fatalf("case %d: %q -> %q: %d edits, minimal is %d\n%s", i, a, b, got, want, render(r))
		}
	}
}

// When the cost limit is hit the diff is longer but still correct.
func TestCostLimitFallsBackToCorrectDiff(t *testing.T) {
	rng := rand.New(rand.NewSource(2))
	for i := 0; i < 500; i++ {
		a, _ := randomText(rng, 40, "abcd")
		b, _ := randomText(rng, 40, "abcd")
		r := CompareCost(a, b, 1)
		if o, n := rebuild(r); o != a || n != b {
			t.Fatalf("case %d: rebuilt %q -> %q", i, o, n)
		}
		checkNumbers(t, r)
	}
}

// Large inputs with scattered edits stay fast and minimal, and wholly
// different large inputs finish quickly thanks to the cost limit.
func TestLargeInputs(t *testing.T) {
	var a, b strings.Builder
	edits := 0
	for i := 0; i < 20000; i++ {
		line := "line " + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + "\n"
		a.WriteString(line)
		if i%500 == 0 {
			b.WriteString("changed\n")
			edits += 2
			continue
		}
		b.WriteString(line)
	}
	start := time.Now()
	r := Compare(a.String(), b.String())
	if r.Added+r.Removed != edits {
		t.Errorf("scattered edits: +%d -%d, want %d edits", r.Added, r.Removed, edits)
	}
	if hunks := r.Hunks(3); len(hunks) != 40 {
		t.Errorf("hunks = %d, want 40", len(hunks))
	}

	rng := rand.New(rand.NewSource(3))
	var x, y strings.Builder
	for i := 0; i < 20000; i++ {
		x.WriteString(string(rune('a'+rng.Intn(26))) + "\n")
		y.WriteString(string(rune('a'+rng.Intn(26))) + "\n")
	}
	r = Compare(x.String(), y.String())
	if o, n := rebuild(r); o != x.String() || n != y.String() {
		t.Error("random large diff does not round-trip")
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("large diffs took %v", d)
	}
}

func TestHunks(t *testing.T) {
	var a, b []string
	for i := 1; i <= 20; i++ {
		a = append(a, string(rune('a'+i)))
	}
	b = append(b, a...)
	b[1] = "X"       // line 2
	b[4] = "Y"       // line 5: merged with line 2 (gap 2 <= 6)
	b = b[:len(b)-1] // delete line 20
	r := Compare(strings.Join(a, "\n")+"\n", strings.Join(b, "\n")+"\n")
	hunks := r.Hunks(3)
	if len(hunks) != 2 {
		t.Fatalf("hunks = %d: %+v", len(hunks), hunks)
	}
	if h := hunks[0]; h.Header() != "@@ -1,8 +1,8 @@" || h.Skipped != 0 {
		t.Errorf("first hunk %s skipped %d", h.Header(), h.Skipped)
	}
	if h := hunks[1]; h.Header() != "@@ -17,4 +17,3 @@" || h.Skipped != 8 {
		t.Errorf("second hunk %s skipped %d", h.Header(), h.Skipped)
	}
	if got := r.Trailing(hunks); got != 0 {
		t.Errorf("trailing = %d", got)
	}

	if hunks := Compare("a\nb\n", "a\nb\n").Hunks(3); len(hunks) != 0 {
		t.Errorf("identical texts have hunks: %+v", hunks)
	}
	h := Compare("", "x\n").Hunks(3)
	if len(h) != 1 || h[0].Header() != "@@ -0,0 +1 @@" {
		t.Errorf("addition to empty file: %+v", h)
	}
	h = Compare("a\nb\nc\nd\ne\nf\n", "a\nb\nc\nd\ne\nf\ng\n").Hunks(0)
	if len(h) != 1 || h[0].Header() != "@@ -6,0 +7 @@" || h[0].Skipped != 6 {
		t.Errorf("append with no context: %+v", h)
	}
}
