package main

import (
	"testing"
)

func TestHasOnlyEmptyWebDocuments(t *testing.T) {
	emptyDoc := &axNode{atspiRole: "document web"}
	populatedDoc := &axNode{
		atspiRole: "document web",
		children:  []*axNode{{atspiRole: "push button", title: "Search"}},
	}
	cutDoc := &axNode{atspiRole: "document web", cut: true}

	if !hasOnlyEmptyWebDocuments([]treePick{
		{node: &axNode{atspiRole: "frame"}, depth: 0},
		{node: emptyDoc, depth: 1},
	}, defaultMaxTreeDepth) {
		t.Fatal("expected empty document web to trigger hint")
	}

	if hasOnlyEmptyWebDocuments([]treePick{
		{node: &axNode{atspiRole: "frame"}, depth: 0},
		{node: populatedDoc, depth: 1},
	}, defaultMaxTreeDepth) {
		t.Fatal("populated document web must not trigger hint")
	}

	if hasOnlyEmptyWebDocuments([]treePick{
		{node: &axNode{atspiRole: "frame"}, depth: 0},
		{node: emptyDoc, depth: 1},
		{node: populatedDoc, depth: 1},
	}, defaultMaxTreeDepth) {
		t.Fatal("mixed empty and populated document web must not trigger hint")
	}

	if hasOnlyEmptyWebDocuments([]treePick{
		{node: &axNode{atspiRole: "frame"}, depth: 0},
		{node: cutDoc, depth: 1},
	}, defaultMaxTreeDepth) {
		t.Fatal("cut document web must not trigger hint")
	}

	if hasOnlyEmptyWebDocuments([]treePick{
		{node: &axNode{atspiRole: "frame"}, depth: 0},
		{node: emptyDoc, depth: 1},
	}, 1) {
		t.Fatal("document web at depth limit must not trigger hint")
	}

	if hasOnlyEmptyWebDocuments([]treePick{
		{node: &axNode{atspiRole: "frame"}, depth: 0},
		{node: &axNode{atspiRole: "push button"}, depth: 1},
	}, defaultMaxTreeDepth) {
		t.Fatal("tree with no document web must not trigger hint")
	}
}

func TestPrioritizedTreeEmptyWebDocumentPipeline(t *testing.T) {
	root := &axNode{
		atspiRole: "frame",
		title:     "Electron Window",
		frame:     &frame{X: 0, Y: 0, Width: 800, Height: 600},
		children: []*axNode{
			{
				atspiRole: "document web",
				title:     "App Page",
				frame:     &frame{X: 0, Y: 40, Width: 800, Height: 560},
			},
		},
	}
	viewport := &frame{Width: 800, Height: 600}
	picks, truncated := prioritizedNodes(root, defaultMaxTreeNodes, defaultMaxTreeDepth, scanLimit(defaultMaxTreeNodes), viewport)
	if truncated {
		t.Fatal("small tree should not be truncated")
	}
	if !hasOnlyEmptyWebDocuments(picks, defaultMaxTreeDepth) {
		t.Fatal("expected prioritized empty document web tree to trigger hint")
	}

	root.children[0].children = []*axNode{{atspiRole: "push button", title: "Play"}}
	picks, truncated = prioritizedNodes(root, defaultMaxTreeNodes, defaultMaxTreeDepth, scanLimit(defaultMaxTreeNodes), viewport)
	if truncated {
		t.Fatal("small populated tree should not be truncated")
	}
	if hasOnlyEmptyWebDocuments(picks, defaultMaxTreeDepth) {
		t.Fatal("populated document web tree must not trigger hint")
	}
}
