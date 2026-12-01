package main

// Names as the runtime reads them: without what a browser adds to a tab's or a window's name that changes on its own.

import (
	"regexp"
	"strings"
)

// chromeMemoryLabel is the memory figure Chrome puts in a tab's accessible name and its window's ("Title - Memory
// usage - 48.1 MB", "Title - High memory usage - 829 MB - Google Chrome"): IDS_TAB_AX_MEMORY_USAGE and
// IDS_TAB_AX_HIGH_MEMORY_USAGE with ui::FormatBytes, the last thing tabs::GetAccessibleTabLabel appends. It changes as
// the page's memory does, so a read of a page that did not change looked changed.
var chromeMemoryLabel = regexp.MustCompile(` - (?:High memory usage|Memory usage) - \d[\d.,]* [KMGTP]?B( - |$)`)

// withoutMemoryLabel is name without Chrome's memory figure.
func withoutMemoryLabel(name string) string {
	if !strings.Contains(name, "emory usage - ") {
		return name
	}
	return chromeMemoryLabel.ReplaceAllString(name, "$1")
}
