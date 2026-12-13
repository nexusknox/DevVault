package diff

import "fmt"

// Hunk is a run of changed lines with surrounding context, like one
// "@@ ... @@" section of a unified diff.
type Hunk struct {
	OldStart, OldLines int
	NewStart, NewLines int
	Lines              []Line
	// Skipped is the number of unchanged lines omitted before this hunk.
	Skipped int
}

// Header returns the hunk's unified diff header, e.g. "@@ -1,3 +1,4 @@".
func (h Hunk) Header() string {
	return fmt.Sprintf("@@ -%s +%s @@", rangeStr(h.OldStart, h.OldLines), rangeStr(h.NewStart, h.NewLines))
}

func rangeStr(start, n int) string {
	if n == 1 {
		return fmt.Sprint(start)
	}
	return fmt.Sprintf("%d,%d", start, n)
}

// Hunks groups the changed lines with up to context unchanged lines
// before and after each change. Hunks whose context would touch are
// merged. Identical texts have no hunks.
func (r *Result) Hunks(context int) []Hunk {
	context = max(context, 0)
	var hunks []Hunk
	n := len(r.Lines)
	end := 0 // first line not yet covered by a hunk
	for i := 0; i < n; {
		if r.Lines[i].Op == Equal {
			i++
			continue
		}
		start := max(i-context, end)
		// Extend over changes separated by at most 2*context unchanged lines.
		j := i
		for {
			for j < n && r.Lines[j].Op != Equal {
				j++
			}
			k := j
			for k < n && r.Lines[k].Op == Equal {
				k++
			}
			if k < n && k-j <= 2*context {
				j = k
				continue
			}
			break
		}
		stop := min(j+context, n)
		hunks = append(hunks, r.makeHunk(start, stop, start-end))
		end, i = stop, stop
	}
	return hunks
}

func (r *Result) makeHunk(from, to, skipped int) Hunk {
	h := Hunk{Lines: r.Lines[from:to], Skipped: skipped}
	// Line numbers before the hunk, for hunks that start with additions
	// or deletions only.
	oldBefore, newBefore := 0, 0
	for _, l := range r.Lines[:from] {
		if l.OldNo != 0 {
			oldBefore = l.OldNo
		}
		if l.NewNo != 0 {
			newBefore = l.NewNo
		}
	}
	for _, l := range h.Lines {
		if l.OldNo != 0 {
			h.OldLines++
		}
		if l.NewNo != 0 {
			h.NewLines++
		}
	}
	// As in unified diffs, an empty range starts at the line before it.
	h.OldStart, h.NewStart = oldBefore, newBefore
	if h.OldLines > 0 {
		h.OldStart++
	}
	if h.NewLines > 0 {
		h.NewStart++
	}
	return h
}

// Trailing reports how many unchanged lines follow the last hunk.
func (r *Result) Trailing(hunks []Hunk) int {
	if len(hunks) == 0 {
		return len(r.Lines)
	}
	covered := 0
	for _, h := range hunks {
		covered += h.Skipped + len(h.Lines)
	}
	return len(r.Lines) - covered
}
