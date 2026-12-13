// Package diff compares two texts line by line.
//
// It implements Myers' O(ND) difference algorithm in its linear-space,
// divide-and-conquer form ("An O(ND) Difference Algorithm and Its
// Variations", Eugene W. Myers, 1986). Lines are compared exactly, byte
// for byte: a line whose ending changed from CRLF to LF, or a last line
// that gained or lost its final newline, counts as changed. The result is
// a minimal edit script unless the inputs are so different that the
// search exceeds its cost limit; the affected region is then reported as
// removed and re-added, which is still a correct (if longer) diff.
//
// The package knows nothing about files or storage. Callers decide which
// inputs are text and small enough to compare.
package diff

import "strings"

// Op says what happened to a line.
type Op int8

const (
	// Equal lines appear in both texts.
	Equal Op = iota
	// Delete lines appear only in the old text.
	Delete
	// Insert lines appear only in the new text.
	Insert
)

// Line is one line of a diff.
type Line struct {
	Op Op
	// Text is the line without its line ending.
	Text string
	// OldNo and NewNo are 1-based line numbers in the old and new text;
	// 0 when the line does not appear there.
	OldNo, NewNo int
	// CR reports that the line ended in "\r\n".
	CR bool
	// NoNewline reports that this is the last line and it has no line
	// ending at all.
	NoNewline bool
}

// Result is the line-by-line comparison of two texts.
type Result struct {
	// Lines lists every line of both texts in order: unchanged lines once,
	// removed lines before the lines that replace them.
	Lines   []Line
	Added   int
	Removed int
	// OnlyLineEndings reports that the texts differ, but only in CRLF
	// versus LF line endings.
	OnlyLineEndings bool
}

// Changed reports whether the texts differ at all.
func (r *Result) Changed() bool { return r.Added > 0 || r.Removed > 0 }

// DefaultMaxCost bounds the edit distance searched for in one step of the
// algorithm. It keeps the worst case near O((N+M)·MaxCost) time.
const DefaultMaxCost = 2000

// Compare diffs two texts with DefaultMaxCost.
func Compare(oldText, newText string) *Result {
	return CompareCost(oldText, newText, DefaultMaxCost)
}

// CompareCost diffs two texts, giving up on finding a minimal diff for any
// region whose edit distance exceeds maxCost (see the package comment).
func CompareCost(oldText, newText string, maxCost int) *Result {
	a, b := split(oldText), split(newText)

	// Give every distinct line an integer so the algorithm compares ints.
	ids := map[string]int{}
	intern := func(ls []rawLine) []int {
		out := make([]int, len(ls))
		for i, l := range ls {
			k := l.key()
			id, ok := ids[k]
			if !ok {
				id = len(ids)
				ids[k] = id
			}
			out[i] = id
		}
		return out
	}
	d := &differ{a: intern(a), b: intern(b), maxCost: max(maxCost, 1)}
	d.run(0, len(d.a), 0, len(d.b))

	res := &Result{Lines: make([]Line, 0, len(d.ops))}
	ai, bi := 0, 0
	for _, op := range d.ops {
		switch op {
		case Equal:
			l := b[bi]
			ai++
			bi++
			res.Lines = append(res.Lines, Line{Op: Equal, Text: l.text, OldNo: ai, NewNo: bi, CR: l.cr, NoNewline: l.noNL})
		case Delete:
			l := a[ai]
			ai++
			res.Removed++
			res.Lines = append(res.Lines, Line{Op: Delete, Text: l.text, OldNo: ai, CR: l.cr, NoNewline: l.noNL})
		case Insert:
			l := b[bi]
			bi++
			res.Added++
			res.Lines = append(res.Lines, Line{Op: Insert, Text: l.text, NewNo: bi, CR: l.cr, NoNewline: l.noNL})
		}
	}
	if res.Changed() {
		res.OnlyLineEndings = normalizeEOL(oldText) == normalizeEOL(newText)
	}
	return res
}

func normalizeEOL(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

type rawLine struct {
	text     string
	cr, noNL bool
}

// key identifies a line exactly, including its line ending. Text files
// never contain NUL bytes, so the suffixes cannot collide with content.
func (l rawLine) key() string {
	k := l.text
	if l.cr {
		k += "\x00r"
	}
	if l.noNL {
		k += "\x00n"
	}
	return k
}

// split breaks s into lines. An empty text has no lines; a text that does
// not end in "\n" has a last line marked noNL.
func split(s string) []rawLine {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, "\n")
	noNL := true
	if parts[len(parts)-1] == "" {
		parts, noNL = parts[:len(parts)-1], false
	}
	out := make([]rawLine, len(parts))
	for i, p := range parts {
		l := rawLine{text: p}
		last := i == len(parts)-1
		if last && noNL {
			l.noNL = true
		} else if strings.HasSuffix(p, "\r") {
			l.text, l.cr = p[:len(p)-1], true
		}
		out[i] = l
	}
	return out
}

// CountLines returns the number of lines Compare would see in s.
func CountLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

type differ struct {
	a, b    []int
	ops     []Op
	maxCost int
}

func (d *differ) emit(op Op, n int) {
	for range n {
		d.ops = append(d.ops, op)
	}
}

// run appends the edit script turning a[a0:a1] into b[b0:b1].
func (d *differ) run(a0, a1, b0, b1 int) {
	prefix := 0
	for a0+prefix < a1 && b0+prefix < b1 && d.a[a0+prefix] == d.b[b0+prefix] {
		prefix++
	}
	d.emit(Equal, prefix)
	a0, b0 = a0+prefix, b0+prefix

	suffix := 0
	for a1-suffix > a0 && b1-suffix > b0 && d.a[a1-suffix-1] == d.b[b1-suffix-1] {
		suffix++
	}
	a1, b1 = a1-suffix, b1-suffix

	switch {
	case a0 == a1:
		d.emit(Insert, b1-b0)
	case b0 == b1:
		d.emit(Delete, a1-a0)
	default:
		if x, y, ok := d.bisect(a0, a1, b0, b1); ok {
			d.run(a0, x, b0, y)
			d.run(x, a1, y, b1)
		} else {
			d.emit(Delete, a1-a0)
			d.emit(Insert, b1-b0)
		}
	}
	d.emit(Equal, suffix)
}

// bisect finds the middle snake of a[a0:a1] and b[b0:b1] by searching
// forward from the start and backward from the end at the same time, and
// returns the point where the two searches meet. Both ranges are
// non-empty and differ in their first and last elements. ok is false when
// the search exceeds the cost limit.
func (d *differ) bisect(a0, a1, b0, b1 int) (x, y int, ok bool) {
	a, b := d.a[a0:a1], d.b[b0:b1]
	n, m := len(a), len(b)
	maxD := (n + m + 1) / 2
	limit := min(maxD, d.maxCost)
	offset := maxD
	size := 2 * maxD
	if size < 2 {
		size = 2
	}
	v1 := make([]int, size+1)
	v2 := make([]int, size+1)
	for i := range v1 {
		v1[i], v2[i] = -1, -1
	}
	v1[offset+1], v2[offset+1] = 0, 0
	delta := n - m
	// When delta is odd the forward search detects the overlap,
	// otherwise the reverse search does.
	front := delta%2 != 0
	// k1start..k1end and k2start..k2end trim diagonals that ran off the
	// edge of the grid.
	k1start, k1end, k2start, k2end := 0, 0, 0, 0

	split := func(x, y int) (int, int, bool) {
		if (x == 0 && y == 0) || (x == n && y == m) {
			// Would not shrink the problem; cannot happen for inputs that
			// differ at both ends, but never recurse forever.
			return 0, 0, false
		}
		return a0 + x, b0 + y, true
	}

	for dd := 0; dd < limit; dd++ {
		for k1 := -dd + k1start; k1 <= dd-k1end; k1 += 2 {
			k1o := offset + k1
			var x1 int
			if k1 == -dd || (k1 != dd && v1[k1o-1] < v1[k1o+1]) {
				x1 = v1[k1o+1]
			} else {
				x1 = v1[k1o-1] + 1
			}
			y1 := x1 - k1
			for x1 < n && y1 < m && a[x1] == b[y1] {
				x1++
				y1++
			}
			v1[k1o] = x1
			switch {
			case x1 > n:
				k1end += 2
			case y1 > m:
				k1start += 2
			case front:
				k2o := offset + delta - k1
				if k2o >= 0 && k2o < size && v2[k2o] != -1 {
					if x2 := n - v2[k2o]; x1 >= x2 {
						return split(x1, y1)
					}
				}
			}
		}
		for k2 := -dd + k2start; k2 <= dd-k2end; k2 += 2 {
			k2o := offset + k2
			var x2 int
			if k2 == -dd || (k2 != dd && v2[k2o-1] < v2[k2o+1]) {
				x2 = v2[k2o+1]
			} else {
				x2 = v2[k2o-1] + 1
			}
			y2 := x2 - k2
			for x2 < n && y2 < m && a[n-x2-1] == b[m-y2-1] {
				x2++
				y2++
			}
			v2[k2o] = x2
			switch {
			case x2 > n:
				k2end += 2
			case y2 > m:
				k2start += 2
			case !front:
				k1o := offset + delta - k2
				if k1o >= 0 && k1o < size && v1[k1o] != -1 {
					x1 := v1[k1o]
					y1 := offset + x1 - k1o
					if x1 >= n-x2 {
						return split(x1, y1)
					}
				}
			}
		}
	}
	return 0, 0, false
}
