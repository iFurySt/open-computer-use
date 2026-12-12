package main

// Combo-box option reading and selection for set_value on non-editable drop-down
// lists. Handles AT-SPI Selection (verifying GTK4 virtualized numbering),
// item action verbs, and pointer-click fallback (e.g., Qt combo popups and GTK4
// drop-down popovers), with read-back verification.

import (
	"strconv"
	"strings"
	"time"
)

const (
	selectReadBackWait = 800 * time.Millisecond
	comboOptionCap     = 600
)

// chooseOption sets a non-editable combo box / drop-down to the option named value.
func chooseOption(app appInfo, window, combo *accessible, value string) (delivered, error) {
	option, labels := comboOption(combo, value)
	if option == nil {
		offered := ""
		if len(labels) > 0 {
			offered = ": it offers " + strings.Join(labels, ", ")
		}
		return delivered{}, refusalf(codeInvalidArgs, "nothing was chosen: %q is not one of this drop-down list's options, and it takes only those%s", limitText(value, 80), offered)
	}
	byPointer := func() (delivered, error) {
		w := inputWindow(window, option)
		return pointerClick(app, w, windowScreenFrame(w, app.pid), linuxRequest{Element: &elementRecord{}}, option, "left", 1)
	}
	return selectElement(option, byPointer)
}

func chosenOption(combo *accessible, children []*accessible) string {
	for _, list := range children {
		if !hasInterface(list.Interfaces(), "Selection") {
			continue
		}
		var ref atspiRef
		if err := list.call(atspiPrefix+"Selection.GetSelectedChild", int32(0)).Store(&ref); err != nil {
			continue
		}
		if option := combo.c.node(ref.Dest, ref.Path); option != nil {
			return itemLabel(option)
		}
	}
	return ""
}

func comboOption(combo *accessible, value string) (*accessible, []string) {
	want, seen := strings.TrimSpace(value), 0
	var labels []string
	level := combo.Children()
	for len(level) > 0 && seen < comboOptionCap {
		var next []*accessible
		for _, node := range level {
			seen++
			children := node.Children()
			if len(children) == 0 {
				label := itemLabel(node)
				if strings.EqualFold(label, want) {
					return node, nil
				}
				if label != "" && len(labels) < 12 {
					labels = append(labels, strconv.Quote(label))
				}
			}
			next = append(next, children...)
		}
		level = next
	}
	return nil, labels
}

func selectElement(element *accessible, byPointer func() (delivered, error)) (delivered, error) {
	combo, label := comboAbove(element), itemLabel(element)
	if combo != nil && label != "" && comboShows(combo, label) {
		return delivered{deliverySatisfied, "select"}, nil
	}
	if combo == nil && element.States().has(stateSelected) {
		return delivered{deliverySatisfied, "select"}, nil
	}
	if combo != nil && element.c.isQt(element.Dest) {
		// Qt's popup list takes a Selection write without updating the combo's choice.
		return pickByPointer(element, combo, label, byPointer)
	}
	// On GTK3, a GtkComboBox exposes its options as menu items under a popup menu:
	// Selection.SelectChild only highlights the menu item without committing the
	// combo box, whereas invoking the item's click/activate action commits it.
	if combo != nil && element.RoleName() == "menu item" {
		if way, ok, err := invokeOptionAction(element, combo, label); ok || err != nil {
			return way, err
		}
	}
	if parent := element.Parent(); parent != nil && hasInterface(parent.Interfaces(), "Selection") {
		index, err := selectionIndex(parent, element)
		if err != nil {
			return delivered{}, err
		}
		if index >= 0 {
			if parent.States().has(stateMultiSel) {
				if _, err := parent.clearSelection(); err != nil && !notDelivered(err) {
					return delivered{}, err
				}
			}
			ok, err := parent.selectChild(index)
			if err != nil && !notDelivered(err) {
				return delivered{}, err
			}
			if ok {
				commitPopover(parent)
				return verifiedVia("atspi_selection"), selectedReadsBack(element, combo, label)
			}
		}
	}
	if way, ok, err := invokeOptionAction(element, combo, label); ok || err != nil {
		return way, err
	}
	if combo != nil {
		return pickByPointer(element, combo, label, byPointer)
	}
	return delivered{}, refusal(codeNotSupported, "the element cannot be selected: neither its container nor the element offers a selection (nothing was sent)")
}

func invokeOptionAction(element, combo *accessible, label string) (delivered, bool, error) {
	for i, action := range element.Actions() {
		switch strings.ToLower(action.Name) {
		case "select", "activate", "click", "press", "toggle":
			ok, err := element.doAction(i, "selecting the item")
			if err != nil {
				return delivered{}, true, err
			}
			if ok {
				return verifiedVia("atspi_action:" + action.Name), true, selectedReadsBack(element, combo, label)
			}
		}
	}
	return delivered{}, false, nil
}

func pickByPointer(element, combo *accessible, label string, byPointer func() (delivered, error)) (delivered, error) {
	way, err := byPointer()
	if err != nil {
		return delivered{}, err
	}
	return verifiedVia(way.via), selectedReadsBack(element, combo, label)
}

func selectionIndex(container, element *accessible) (int, error) {
	index := element.IndexInParent()
	if index < 0 {
		return -1, nil
	}
	child := container.ChildAt(index)
	if child == nil || child.ref() != element.ref() {
		return -1, refusal(codeStale, "the row's index no longer names it in its list; read the window again (nothing was sent)")
	}
	if isGTK4(container) && !countedSelection(container) {
		return -1, nil
	}
	return index, nil
}

func countedSelection(container *accessible) bool {
	count := container.ChildCount()
	if count <= 0 {
		return false
	}
	exists := func(i int) bool {
		var selected bool
		err := container.call(atspiPrefix+"Selection.IsChildSelected", int32(i)).Store(&selected)
		return err == nil
	}
	return exists(count-1) && !exists(count)
}

func commitPopover(list *accessible) {
	node := list.Parent()
	for depth := 0; node != nil && depth < 6; depth++ {
		for i, action := range node.Actions() {
			if strings.EqualFold(action.Name, "default.activate") {
				_, _ = node.doAction(i, "committing the choice")
				return
			}
		}
		node = node.Parent()
	}
}

func selectedReadsBack(element, combo *accessible, label string) error {
	for deadline := time.Now().Add(selectReadBackWait); ; time.Sleep(valuePoll) {
		if combo != nil && label != "" {
			if comboShows(combo, label) {
				return nil
			}
		} else if element.States().has(stateSelected) {
			return nil
		}
		if time.Now().After(deadline) {
			return uncertain("the app took the selection but the control does not show the chosen option; read the window before trying again")
		}
	}
}

func comboShows(combo *accessible, label string) bool {
	want := strings.TrimSpace(label)
	if name := strings.TrimSpace(combo.Name()); name != "" {
		return name == want
	}
	if lbl := firstLabel(combo); lbl != "" {
		return lbl == want
	}
	return chosenOption(combo, combo.Children()) == want
}

func itemLabel(item *accessible) string {
	if name := strings.TrimSpace(item.Name()); name != "" {
		return name
	}
	return unnamedLabel(item, item.RoleName(), item.Children())
}
