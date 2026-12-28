package export

import (
	"bytes"
	"fmt"
	"strings"
)

const (
	contextLines = 3
	// maxCells bounds the comparison table. Past it, the differing middle is
	// shown as replaced outright, which is still correct.
	maxCells = 4_000_000
)

type diffLine struct {
	op   byte // ' ', '-', or '+'
	text string
}

// Diff renders a unified diff, or "" if there is no difference. A nil side is
// a file that does not exist.
func Diff(name string, from, to []byte) string {
	if bytes.Equal(from, to) {
		return ""
	}
	lines := compare(splitLines(from), splitLines(to))

	var b strings.Builder
	header := func(sign, prefix string, missing bool) {
		if missing {
			fmt.Fprintf(&b, "%s /dev/null\n", sign)
		} else {
			fmt.Fprintf(&b, "%s %s/%s\n", sign, prefix, name)
		}
	}
	header("---", "a", from == nil)
	header("+++", "b", to == nil)

	for i := 0; i < len(lines); {
		if lines[i].op == ' ' {
			i++
			continue
		}
		start := max(i-contextLines, 0)
		// Extend over changes separated by little enough context to share a hunk.
		end := i
		for j := i; j < len(lines) && j <= end+2*contextLines; j++ {
			if lines[j].op != ' ' {
				end = j
			}
		}
		stop := min(end+contextLines+1, len(lines))

		oldLine, newLine := 1, 1
		for _, l := range lines[:start] {
			if l.op != '+' {
				oldLine++
			}
			if l.op != '-' {
				newLine++
			}
		}
		oldCount, newCount := 0, 0
		for _, l := range lines[start:stop] {
			if l.op != '+' {
				oldCount++
			}
			if l.op != '-' {
				newCount++
			}
		}
		if oldCount == 0 {
			oldLine--
		}
		if newCount == 0 {
			newLine--
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oldLine, oldCount, newLine, newCount)
		for _, l := range lines[start:stop] {
			b.WriteByte(l.op)
			b.WriteString(l.text)
			if !strings.HasSuffix(l.text, "\n") {
				b.WriteString("\n\\ No newline at end of file\n")
			}
		}
		i = stop
	}
	return b.String()
}

func splitLines(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	lines := strings.SplitAfter(string(b), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func compare(a, b []string) []diffLine {
	var head, tail []diffLine
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		head = append(head, diffLine{' ', a[0]})
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		tail = append(tail, diffLine{' ', a[len(a)-1]})
		a, b = a[:len(a)-1], b[:len(b)-1]
	}

	out := head
	if len(a)*len(b) > maxCells {
		for _, l := range a {
			out = append(out, diffLine{'-', l})
		}
		for _, l := range b {
			out = append(out, diffLine{'+', l})
		}
	} else {
		// common[i][j] is the longest common subsequence of a[i:] and b[j:].
		common := make([][]int32, len(a)+1)
		for i := range common {
			common[i] = make([]int32, len(b)+1)
		}
		for i := len(a) - 1; i >= 0; i-- {
			for j := len(b) - 1; j >= 0; j-- {
				if a[i] == b[j] {
					common[i][j] = common[i+1][j+1] + 1
				} else {
					common[i][j] = max(common[i+1][j], common[i][j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(a) || j < len(b) {
			switch {
			case i < len(a) && j < len(b) && a[i] == b[j]:
				out = append(out, diffLine{' ', a[i]})
				i, j = i+1, j+1
			case j == len(b) || i < len(a) && common[i+1][j] >= common[i][j+1]:
				out = append(out, diffLine{'-', a[i]})
				i++
			default:
				out = append(out, diffLine{'+', b[j]})
				j++
			}
		}
	}
	for i := len(tail) - 1; i >= 0; i-- {
		out = append(out, tail[i])
	}
	return out
}
