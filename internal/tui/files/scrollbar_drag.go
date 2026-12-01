package files

// scrollbar_drag.go — the rail's scrollbar gesture, mirroring the diff rail's so the two feel the same.

// ScrollbarHit reports whether a PANE-LOCAL x and a terminal y are on the rail's scrollbar column — the
// rail's right-most cell, over its body rows.
func (m *Model) ScrollbarHit(localX, termY int) bool {
	if m.Width <= 0 {
		return false
	}
	if localX != m.Width-1 {
		return false
	}
	return termY >= PaneBodyRow && termY < PaneBodyRow+m.ViewHeight()
}

// ScrollbarThumbAt reports whether a terminal row is on the THUMB rather than the track.
func (m *Model) ScrollbarThumbAt(termY int) bool {
	start, length := ScrollbarThumb(m.ScrollOffset(), m.ViewHeight(), m.LineCount())
	if length == 0 {
		return false
	}
	row := termY - PaneBodyRow
	return row >= start && row < start+length
}

// ScrollbarJumpTo moves the viewport so the terminal row it is given maps to the same relative position.
func (m *Model) ScrollbarJumpTo(termY int) {
	row := termY - PaneBodyRow
	viewH := m.ViewHeight()
	total := m.LineCount()
	if viewH < 1 || total <= viewH {
		return
	}
	reach := m.MaxScroll()
	row -= viewH / 2
	if row < 0 {
		row = 0
	}
	if row > reach {
		row = reach
	}
	m.setActiveScroll(row)
}

// ScrollbarDragStart begins a bar gesture, returning whether the grab landed on the THUMB (a thumb press
// does NOT jump — the operator is grabbing the thumb, not the track).
func (m *Model) ScrollbarDragStart(termY int) bool {
	onThumb := m.ScrollbarThumbAt(termY)
	if !onThumb {
		m.ScrollbarJumpTo(termY)
	}
	m.dragFromY = termY
	m.dragScroll = m.ScrollOffset()
	m.dragActive = true
	return onThumb
}

// ScrollbarDragTo moves the viewport with the pointer, so the grabbed point of the bar stays under it.
func (m *Model) ScrollbarDragTo(termY int) {
	if !m.dragActive {
		return
	}
	viewH := m.ViewHeight()
	total := m.LineCount()
	if viewH < 1 || total <= viewH {
		return
	}
	_, thumbLen := ScrollbarThumb(m.ScrollOffset(), viewH, total)
	travel := viewH - thumbLen
	reach := m.MaxScroll()
	if travel <= 0 || reach <= 0 {
		return
	}
	m.setActiveScroll(m.dragScroll + (termY-m.dragFromY)*reach/travel)
}

// ScrollbarDragEnd ends the gesture, so the rail stops following a pointer that is no longer held.
func (m *Model) ScrollbarDragEnd() { m.dragActive = false }

// Dragging reports whether a scrollbar gesture is live.
func (m *Model) Dragging() bool { return m.dragActive }

// setActiveScroll writes the active viewport's offset and clamps it.
func (m *Model) setActiveScroll(v int) {
	if m.mode == ModeFile {
		m.fileScroll = v
	} else {
		m.treeScroll = v
	}
	m.clampScroll()
}
