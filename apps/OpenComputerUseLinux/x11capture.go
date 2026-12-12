package main

// Window pictures on X11. A compositing manager keeps each window's own pixels off screen (Composite
// NameWindowPixmap), so a covered window still gives its own picture. Without one the screen holds only what shows: a
// crop of it is the window only when no mapped window above overlaps it. A covered window is redirected for the one
// read, and its pixmap is used only when the window's repaint after the redirect covers what was hidden and the rest
// equals what the screen showed; anything else is refused as covered, never returned as the window. The window must
// keep its place through the read.

import (
	"errors"
	"fmt"
	"image"
	"time"

	"github.com/jezek/xgb/composite"
	"github.com/jezek/xgb/damage"
	"github.com/jezek/xgb/xproto"
)

const (
	// redirectWait is how long the redirect's own damage report may take; repaintWait how long the client's repaint
	// after it may take, measured on GTK3/GTK4/Qt.
	redirectWait = 100 * time.Millisecond
	repaintWait  = 300 * time.Millisecond
	// damagePoll is the step of the wait for damage events (xgb delivers them only to a reader).
	damagePoll = 2 * time.Millisecond
)

var errCovered = refusal(codeStateUnavailable, "another window covers this one and no compositor keeps its pixels, so its picture would show the other window; bring it to the front or read it without a picture")

// readImage reads rect of a drawable in horizontal bands (a GetImage reply is limited in size).
func (x *x11Backend) readImage(drawable xproto.Drawable, rect image.Rectangle) (*image.RGBA, error) {
	width, height := rect.Dx(), rect.Dy()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	band := maxIntValue(1, minIntValue(256, (1<<22)/(width*4)))
	for top := 0; top < height; top += band {
		rows := minIntValue(band, height-top)
		reply, err := xproto.GetImage(x.conn, xproto.ImageFormatZPixmap, drawable,
			int16(rect.Min.X), int16(rect.Min.Y+top), uint16(width), uint16(rows), 0xffffffff).Reply()
		if err != nil {
			return nil, fmt.Errorf("X GetImage failed: %w", err)
		}
		stride := len(reply.Data) / rows
		for row := 0; row < rows; row++ {
			for col := 0; col < width; col++ {
				i := row*stride + col*4
				if i+2 >= len(reply.Data) {
					break
				}
				o := img.PixOffset(col, top+row)
				img.Pix[o], img.Pix[o+1], img.Pix[o+2], img.Pix[o+3] = reply.Data[i+2], reply.Data[i+1], reply.Data[i], 0xff
			}
		}
	}
	return img, nil
}

// windowPlace is where a client window's visible part is: the client, the top-level window holding it (the window
// manager's frame, or the client itself), and that part in the client's and the top-level's coordinates and on the
// screen.
type windowPlace struct {
	client, top            xproto.Window
	inClient, inTop, onScr image.Rectangle
}

func (x *x11Backend) placeOf(client xproto.Window) (windowPlace, error) {
	top, err := x.topLevel(client)
	if err != nil {
		return windowPlace{}, err
	}
	geometry, err := xproto.GetGeometry(x.conn, xproto.Drawable(client)).Reply()
	if err != nil {
		return windowPlace{}, err
	}
	inTop, err := xproto.TranslateCoordinates(x.conn, client, top, 0, 0).Reply()
	if err != nil {
		return windowPlace{}, err
	}
	onScr, err := xproto.TranslateCoordinates(x.conn, client, x.root, 0, 0).Reply()
	if err != nil {
		return windowPlace{}, err
	}
	visible := visibleFrame(frame{Width: float64(geometry.Width), Height: float64(geometry.Height)}, shadowOf(x.property(client, "_GTK_FRAME_EXTENTS", 4)))
	part := image.Rect(int(visible.X), int(visible.Y), int(visible.X+visible.Width), int(visible.Y+visible.Height))
	if part.Empty() {
		return windowPlace{}, errors.New("empty window")
	}
	return windowPlace{client: client, top: top, inClient: part, inTop: part.Add(image.Pt(int(inTop.DstX), int(inTop.DstY))),
		onScr: part.Add(image.Pt(int(onScr.DstX), int(onScr.DstY)))}, nil
}

// topLevel is the root's child holding client: the window manager's frame, or the client itself.
func (x *x11Backend) topLevel(client xproto.Window) (xproto.Window, error) {
	top := client
	for i := 0; i < 16; i++ {
		tree, err := xproto.QueryTree(x.conn, top).Reply()
		if err != nil {
			return 0, err
		}
		if tree.Parent == x.root || tree.Parent == 0 {
			break
		}
		top = tree.Parent
	}
	return top, nil
}

// CaptureWindow is a client window's visible pixels, as macOS's window capture gives them,
// with any mapped same-PID override-redirect popups/menus composited where they overlap.
func (x *x11Backend) CaptureWindow(client xproto.Window) (*image.RGBA, error) {
	defer x.lock()()
	place, err := x.placeOf(client)
	if err != nil {
		return nil, err
	}
	img, err := x.readWindow(place)
	if err != nil {
		return nil, err
	}
	if after, err := x.placeOf(client); err != nil || after != place {
		return nil, refusal(codeStale, "the window moved, resized or closed while it was captured; capture it again")
	}
	x.compositePopups(client, place, img)
	return img, nil
}

// compositePopups overlays any mapped override-redirect popups/menus owned by
// the same PID onto dst where they overlap place.onScr, ignoring our own cursor overlay.
func (x *x11Backend) compositePopups(client xproto.Window, place windowPlace, dst *image.RGBA) {
	pids := x.cardinals(client, "_NET_WM_PID")
	if len(pids) == 0 {
		return
	}
	ownerPID := pids[0]
	above, err := x.stackedAbove(place.top)
	if err != nil || len(above) == 0 {
		return
	}
	attrs := make([]xproto.GetWindowAttributesCookie, len(above))
	geoms := make([]xproto.GetGeometryCookie, len(above))
	pidCookies := make([]xproto.GetPropertyCookie, len(above))
	for i, w := range above {
		attrs[i] = xproto.GetWindowAttributes(x.conn, w)
		geoms[i] = xproto.GetGeometry(x.conn, xproto.Drawable(w))
		pidCookies[i] = x.getProperty(w, "_NET_WM_PID", 1)
	}
	for i, w := range above {
		a, aerr := attrs[i].Reply()
		g, gerr := geoms[i].Reply()
		p := decodeCardinals(propertyValue(pidCookies[i]))
		if aerr != nil || gerr != nil || !a.OverrideRedirect || a.MapState != xproto.MapStateViewable || a.Class == xproto.WindowClassInputOnly {
			continue
		}
		if len(p) == 0 || p[0] != ownerPID {
			continue
		}
		popRect := image.Rect(int(g.X), int(g.Y), int(g.X)+int(g.Width), int(g.Y)+int(g.Height))
		overlap := popRect.Intersect(place.onScr)
		if overlap.Empty() {
			continue
		}
		srcRect := overlap.Sub(popRect.Min)
		popImg, err := x.readPopupImage(w, srcRect)
		if err != nil || popImg == nil {
			continue
		}
		dstOff := overlap.Min.Sub(place.onScr.Min)
		for row := 0; row < overlap.Dy(); row++ {
			for col := 0; col < overlap.Dx(); col++ {
				so := popImg.PixOffset(col, row)
				do := dst.PixOffset(dstOff.X+col, dstOff.Y+row)
				copy(dst.Pix[do:do+4], popImg.Pix[so:so+4])
			}
		}
	}
}

func (x *x11Backend) readPopupImage(popup xproto.Window, rect image.Rectangle) (*image.RGBA, error) {
	if x.composite {
		if pixmap, err := xproto.NewPixmapId(x.conn); err == nil {
			if composite.NameWindowPixmapChecked(x.conn, popup, pixmap).Check() == nil {
				defer xproto.FreePixmap(x.conn, pixmap)
				return x.readImage(xproto.Drawable(pixmap), rect)
			}
		}
	}
	return x.readImage(xproto.Drawable(popup), rect)
}

func (x *x11Backend) readWindow(place windowPlace) (*image.RGBA, error) {
	if img, err := x.readOwnPixmap(place); err == nil {
		return img, nil // a compositing manager keeps the window redirected
	}
	onScreen := place.onScr.Intersect(image.Rect(0, 0, x.screenW, x.screenH))
	hidden, err := x.hiddenParts(place.top, onScreen)
	if err != nil {
		return nil, err
	}
	if len(hidden) == 0 && onScreen == place.onScr {
		return x.readImage(xproto.Drawable(x.root), onScreen)
	}
	if !x.composite || !x.damage {
		return nil, errCovered
	}
	return x.readRedirected(place, onScreen, hidden)
}

func (x *x11Backend) readOwnPixmap(place windowPlace) (*image.RGBA, error) {
	if !x.composite {
		return nil, errors.New("no Composite extension")
	}
	pixmap, err := xproto.NewPixmapId(x.conn)
	if err != nil {
		return nil, err
	}
	if err := composite.NameWindowPixmapChecked(x.conn, place.top, pixmap).Check(); err != nil {
		return nil, err
	}
	defer xproto.FreePixmap(x.conn, pixmap)
	return x.readImage(xproto.Drawable(pixmap), place.inTop)
}

// hiddenParts is what of rect (screen coordinates) the mapped windows stacked above top cover, in top's
// coordinates relative to rect. The root's children are every top-level window, managed or override-redirect
// (menus, tooltips), bottom to top.
func (x *x11Backend) hiddenParts(top xproto.Window, rect image.Rectangle) ([]image.Rectangle, error) {
	windows, err := x.stackedAbove(top)
	if err != nil {
		return nil, err
	}
	attributes := make([]xproto.GetWindowAttributesCookie, len(windows))
	geometries := make([]xproto.GetGeometryCookie, len(windows))
	for i, w := range windows {
		attributes[i], geometries[i] = xproto.GetWindowAttributes(x.conn, w), xproto.GetGeometry(x.conn, xproto.Drawable(w))
	}
	var hidden []image.Rectangle
	for i := range windows {
		a, aerr := attributes[i].Reply()
		g, gerr := geometries[i].Reply()
		if aerr != nil || gerr != nil {
			continue // gone since the tree was read
		}
		if a.MapState != xproto.MapStateViewable || a.Class == xproto.WindowClassInputOnly {
			continue
		}
		over := image.Rect(int(g.X), int(g.Y), int(g.X)+int(g.Width)+2*int(g.BorderWidth), int(g.Y)+int(g.Height)+2*int(g.BorderWidth))
		if part := over.Intersect(rect); !part.Empty() {
			hidden = append(hidden, part.Sub(rect.Min))
		}
	}
	return hidden, nil
}

// stackedAbove is the top-level windows stacked above top, bottom to top.
func (x *x11Backend) stackedAbove(top xproto.Window) ([]xproto.Window, error) {
	tree, err := xproto.QueryTree(x.conn, x.root).Reply()
	if err != nil {
		return nil, err
	}
	for i, child := range tree.Children {
		if child == top {
			return tree.Children[i+1:], nil
		}
	}
	return nil, errCovered // not a top-level window: nothing tells what is over it
}

// readRedirected redirects the client window, where its toolkit draws, for one read of its own pixmap (onScreen is
// the part to read, in screen coordinates; hidden what covers it, relative to onScreen). Each way the paint can go
// unproven is named in the refusal.
func (x *x11Backend) readRedirected(place windowPlace, onScreen image.Rectangle, hidden []image.Rectangle) (*image.RGBA, error) {
	shown, err := x.readImage(xproto.Drawable(x.root), onScreen)
	if err != nil {
		return nil, err
	}
	area := onScreen.Sub(place.onScr.Min).Add(place.inClient.Min) // in the client's coordinates, as damage reports them
	watch, pixmap, undo, err := x.redirect(place.client)
	if err != nil {
		return nil, err
	}
	defer undo()
	exposed := make([]image.Rectangle, len(hidden))
	for i, part := range hidden {
		exposed[i] = part.Add(area.Min)
	}
	repainted, ok := x.repaintAfterRedirect(place.client, watch, exposed)
	if !ok {
		return nil, coveredBecause("the redirect gave no damage report")
	}
	own, err := x.readImage(xproto.Drawable(pixmap), area)
	if err != nil {
		return nil, err
	}
	if reason := provenPaint(own, shown, repainted.Sub(area.Min), hidden); reason != "" {
		return nil, coveredBecause(reason)
	}
	return own, nil
}

func coveredBecause(reason string) error {
	return refusal(codeStateUnavailable, errCovered.Error()+" ("+reason+")")
}

// redirect watches a window's damage, then redirects it and names its pixmap; undo ends all three. The damage watch
// comes first, so the redirect's own report is not missed.
func (x *x11Backend) redirect(top xproto.Window) (damage.Damage, xproto.Pixmap, func(), error) {
	watch, err := damage.NewDamageId(x.conn)
	if err == nil {
		err = damage.CreateChecked(x.conn, watch, xproto.Drawable(top), damage.ReportLevelBoundingBox).Check()
	}
	if err != nil {
		return 0, 0, nil, err
	}
	pixmap, err := xproto.NewPixmapId(x.conn)
	if err != nil || composite.RedirectWindowChecked(x.conn, top, composite.RedirectAutomatic).Check() != nil {
		damage.Destroy(x.conn, watch)
		return 0, 0, nil, errCovered
	}
	undo := func() {
		composite.UnredirectWindow(x.conn, top, composite.RedirectAutomatic)
		damage.Destroy(x.conn, watch)
	}
	if composite.NameWindowPixmapChecked(x.conn, top, pixmap).Check() != nil {
		undo()
		return 0, 0, nil, errCovered
	}
	return watch, pixmap, func() { xproto.FreePixmap(x.conn, pixmap); undo() }, nil
}

// repaintAfterRedirect waits for the redirect's own damage report, drops it, asks the client to paint each exposed
// part (what covered the window) again, and gathers the repaint reports until they cover every one, for at most
// repaintWait: the bounding box of what the client drew after that, in the client's coordinates. A repaint the client
// made before the drop is merged into the redirect's own report and cannot be told from it, so the parts are exposed
// again (ClearArea with exposures: they are covered on the screen, so nothing shows). It stops at the first report
// that completes the cover: the client drew that part before the server reported it. ok false: the redirect never
// reported, so nothing about the pixmap is known.
func (x *x11Backend) repaintAfterRedirect(client xproto.Window, watch damage.Damage, exposed []image.Rectangle) (image.Rectangle, bool) {
	if _, ok := x.damageWithin(watch, redirectWait, func(image.Rectangle) bool { return true }); !ok {
		return image.Rectangle{}, false
	}
	damage.Subtract(x.conn, watch, 0, 0)
	_ = x.sync()
	x.drainEvents()
	for _, part := range exposed {
		xproto.ClearArea(x.conn, true, client, int16(part.Min.X), int16(part.Min.Y), uint16(part.Dx()), uint16(part.Dy()))
	}
	repainted, _ := x.damageWithin(watch, repaintWait, func(box image.Rectangle) bool {
		for _, part := range exposed {
			if !part.In(box) {
				return false
			}
		}
		return true
	})
	return repainted, true
}

// damageWithin gathers watch's damage reports for up to wait, stopping once done holds for what they cover.
func (x *x11Backend) damageWithin(watch damage.Damage, wait time.Duration, done func(image.Rectangle) bool) (image.Rectangle, bool) {
	var box image.Rectangle
	seen := false
	for deadline := time.Now().Add(wait); time.Now().Before(deadline); {
		event, _ := x.conn.PollForEvent()
		notify, ok := event.(damage.NotifyEvent)
		if event == nil {
			time.Sleep(damagePoll)
			continue
		}
		x.noteEvent(event)
		if !ok || notify.Damage != watch {
			continue
		}
		r := image.Rect(int(notify.Area.X), int(notify.Area.Y), int(notify.Area.X)+int(notify.Area.Width), int(notify.Area.Y)+int(notify.Area.Height))
		box, seen = box.Union(r), true
		if done(box) {
			break
		}
	}
	return box, seen
}

// provenPaint is why a redirected pixmap is not proven the window's own paint, "" when it is is_proven, made
// exact for a window repainting only what was exposed): the client's repaint covers every hidden part, and outside
// the repaint the pixmap equals the screen read before the redirect, where nothing covered the window. All
// rectangles are relative to the read area.
func provenPaint(own, shown *image.RGBA, repainted image.Rectangle, hidden []image.Rectangle) string {
	for _, part := range hidden {
		if !part.In(repainted) {
			return fmt.Sprintf("its repaint %v did not cover the hidden part %v", repainted, part)
		}
	}
	bounds := own.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if image.Pt(x, y).In(repainted) {
				continue
			}
			o := own.PixOffset(x, y)
			if own.Pix[o] != shown.Pix[o] || own.Pix[o+1] != shown.Pix[o+1] || own.Pix[o+2] != shown.Pix[o+2] {
				return fmt.Sprintf("its pixmap differs from the screen at %d,%d, outside the repaint", x, y)
			}
		}
	}
	return ""
}
