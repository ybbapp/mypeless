package agentcli

func (file *FileDiff) compare(before, after []string, limit int) {
	appendLine := func(prefix, line string) {
		if len(file.Lines) < limit {
			file.Lines = append(file.Lines, prefix+line)
		} else if limit > 0 {
			file.Lines[limit-1] = "... (truncated)"
		}
	}
	pending := -1
	changed := false
	emit := func(prefix, line string) {
		if pending >= 0 {
			appendLine("  ", before[pending])
			pending = -1
		}
		if prefix == "+ " {
			file.Added++
		} else {
			file.Removed++
		}
		appendLine(prefix, line)
		changed = true
	}
	if len(before) > 400 || len(after) > 400 {
		unmatched(before, after, func(line string) { emit("- ", line) })
		unmatched(after, before, func(line string) { emit("+ ", line) })
		return
	}
	lengths := make([][]int, len(before)+1)
	for row := len(before); row >= 0; row-- {
		lengths[row] = make([]int, len(after)+1)
		if row == len(before) {
			continue
		}
		for col := len(after) - 1; col >= 0; col-- {
			if before[row] == after[col] {
				lengths[row][col] = 1 + lengths[row+1][col+1]
			} else {
				lengths[row][col] = max(lengths[row+1][col], lengths[row][col+1])
			}
		}
	}
	row, col := 0, 0
	for row < len(before) || col < len(after) {
		switch {
		case row < len(before) && col < len(after) && before[row] == after[col]:
			if changed {
				appendLine("  ", before[row])
				changed = false
			} else {
				pending = row
			}
			row++
			col++
		case col == len(after) || row < len(before) && lengths[row+1][col] >= lengths[row][col+1]:
			emit("- ", before[row])
			row++
		default:
			emit("+ ", after[col])
			col++
		}
	}
}

func unmatched(lines, other []string, emit func(string)) {
	counts := make(map[string]int)
	for _, line := range other {
		counts[line]++
	}
	for _, line := range lines {
		if counts[line] > 0 {
			counts[line]--
		} else {
			emit(line)
		}
	}
}
