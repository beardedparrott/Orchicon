package commands

// ModelPageSize is the model-list page size.
const ModelPageSize = 15

// Page clamps page into range and slices items. Returns the slice, the actual
// 1-based page, and the total number of pages (0 when items is empty).
func Page[T any](items []T, page, size int) (slice []T, actualPage, pages int) {
	if size <= 0 {
		size = ModelPageSize
	}
	if len(items) == 0 {
		return nil, 1, 0
	}
	pages = (len(items) + size - 1) / size
	if page < 1 {
		page = 1
	}
	if page > pages {
		page = pages
	}
	lo := (page - 1) * size
	hi := lo + size
	if hi > len(items) {
		hi = len(items)
	}
	return items[lo:hi], page, pages
}

// ModeArg maps a user-typed mode word to its askmode value. String literals on
// purpose (this package is plane-free); internal/messaging asserts they equal
// the internal/askmode constants.
func ModeArg(s string) (mode string, ok bool) {
	switch s {
	case "brainstorm":
		return "brainstorm", true
	case "iteration":
		return "iteration", true
	case "quick", "quick_work", "quickwork":
		return "quick_work", true
	}
	return "", false
}
