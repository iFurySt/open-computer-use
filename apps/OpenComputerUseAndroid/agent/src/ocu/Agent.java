package ocu;

import android.accessibilityservice.AccessibilityServiceInfo;
import android.app.UiAutomation;
import android.graphics.Bitmap;
import android.graphics.Rect;
import android.os.Bundle;
import android.os.HandlerThread;
import android.os.Looper;
import android.os.SystemClock;
import android.util.Base64;
import android.view.InputDevice;
import android.view.KeyCharacterMap;
import android.view.KeyEvent;
import android.view.MotionEvent;
import android.view.accessibility.AccessibilityEvent;
import android.view.accessibility.AccessibilityNodeInfo;
import android.view.accessibility.AccessibilityWindowInfo;

import java.io.BufferedReader;
import java.io.ByteArrayOutputStream;
import java.io.FileDescriptor;
import java.io.FileOutputStream;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.lang.reflect.Constructor;
import java.lang.reflect.Method;
import java.nio.charset.StandardCharsets;
import java.util.List;

/**
 * OpenComputerUse's on-device agent: a persistent UiAutomation client started with app_process from adb shell.
 * Reads the accessibility tree WITHOUT waiting for the screen to go idle (so screens that never settle, like a
 * ticking clock, are readable), injects input in-process, takes JPEG screenshots, and waits for the screen to settle
 * by watching accessibility events. One command per line on stdin; every reply is "OK <n>\n" + n bytes, or "ERR <msg>\n".
 *
 *   adb push agent.dex /data/local/tmp/ocu-agent.dex
 *   adb shell -T CLASSPATH=/data/local/tmp/ocu-agent.dex app_process /system/bin ocu.Agent
 */
public final class Agent {
    private static UiAutomation ua;
    private static volatile long lastEventAt = 0, lastStructuralAt = 0, lastWindowChangeAt = 0;
    private static volatile int structuralCount = 0, textOnlyCount = 0;
    private static long actionAt = 0;
    private static int prefetch = 0;
    private static boolean fromWindows = true;
    private static final OutputStream OUT = new FileOutputStream(FileDescriptor.out);

    public static void main(String[] args) throws Exception {
        // The accessibility client posts to the main looper, which app_process does not prepare: prepare and run it here,
        // and serve commands on another thread.
        Looper.prepareMainLooper();
        Thread worker = new Thread(() -> {
            try { serve(args); } catch (Throwable t) { System.err.println("ocu-agent: " + t); }
            disconnect();
            System.exit(0);
        }, "ocu-commands");
        worker.start();
        Looper.loop();
    }

    private static void serve(String[] args) throws Exception {
        HandlerThread thread = new HandlerThread("ocu-uia");
        thread.start();
        ua = make(thread.getLooper());
        AccessibilityServiceInfo info = ua.getServiceInfo();
        if (info != null) {
            info.flags |= AccessibilityServiceInfo.FLAG_RETRIEVE_INTERACTIVE_WINDOWS | AccessibilityServiceInfo.FLAG_REPORT_VIEW_IDS;
            boolean compressed = args.length > 0 && args[0].equals("compressed");
            if (compressed) info.flags &= ~AccessibilityServiceInfo.FLAG_INCLUDE_NOT_IMPORTANT_VIEWS;
            else info.flags |= AccessibilityServiceInfo.FLAG_INCLUDE_NOT_IMPORTANT_VIEWS;
            ua.setServiceInfo(info);
        }
        ua.setOnAccessibilityEventListener(Agent::onEvent);
        Runtime.getRuntime().addShutdownHook(new Thread(Agent::disconnect));
        reply("ready".getBytes(StandardCharsets.UTF_8));
        BufferedReader in = new BufferedReader(new InputStreamReader(System.in, StandardCharsets.UTF_8));
        String line;
        while ((line = in.readLine()) != null) {
            line = line.trim();
            if (line.isEmpty()) continue;
            try {
                if (!handle(line)) break;
            } catch (Throwable t) {
                err(t.getClass().getSimpleName() + ": " + t.getMessage());
            }
        }
    }

    private static UiAutomation make(Looper looper) throws Exception {
        Class<?> connClass = Class.forName("android.app.UiAutomationConnection");
        Constructor<?> cc = connClass.getDeclaredConstructor();
        cc.setAccessible(true);
        Object conn = cc.newInstance();
        Class<?> iconn = Class.forName("android.app.IUiAutomationConnection");
        Constructor<UiAutomation> k = UiAutomation.class.getDeclaredConstructor(Looper.class, iconn);
        k.setAccessible(true);
        UiAutomation u = k.newInstance(looper, conn);
        try {
            Method m = UiAutomation.class.getDeclaredMethod("connect", int.class);
            m.setAccessible(true);
            m.invoke(u, UiAutomation.FLAG_DONT_SUPPRESS_ACCESSIBILITY_SERVICES);
        } catch (NoSuchMethodException e) {
            Method m = UiAutomation.class.getDeclaredMethod("connect");
            m.setAccessible(true);
            m.invoke(u);
        }
        return u;
    }

    private static void disconnect() {
        try {
            Method m = UiAutomation.class.getDeclaredMethod("disconnect");
            m.setAccessible(true);
            m.invoke(ua);
        } catch (Throwable ignored) { }
    }

    private static void onEvent(AccessibilityEvent e) {
        long t = SystemClock.uptimeMillis();
        lastEventAt = t;
        int type = e.getEventType();
        if (type == AccessibilityEvent.TYPE_WINDOW_CONTENT_CHANGED && e.getContentChangeTypes() == AccessibilityEvent.CONTENT_CHANGE_TYPE_TEXT) { textOnlyCount++; return; }
        switch (type) {
            case AccessibilityEvent.TYPE_NOTIFICATION_STATE_CHANGED:
            case AccessibilityEvent.TYPE_ANNOUNCEMENT:
            case AccessibilityEvent.TYPE_VIEW_HOVER_ENTER:
            case AccessibilityEvent.TYPE_VIEW_HOVER_EXIT:
            case AccessibilityEvent.TYPE_TOUCH_INTERACTION_START:
            case AccessibilityEvent.TYPE_TOUCH_INTERACTION_END:
            case AccessibilityEvent.TYPE_TOUCH_EXPLORATION_GESTURE_START:
            case AccessibilityEvent.TYPE_TOUCH_EXPLORATION_GESTURE_END:
            case AccessibilityEvent.TYPE_GESTURE_DETECTION_START:
            case AccessibilityEvent.TYPE_GESTURE_DETECTION_END:
            case AccessibilityEvent.TYPE_VIEW_ACCESSIBILITY_FOCUSED:
            case AccessibilityEvent.TYPE_VIEW_ACCESSIBILITY_FOCUS_CLEARED:
                return;
            default:
        }
        if (type == AccessibilityEvent.TYPE_WINDOW_STATE_CHANGED || type == AccessibilityEvent.TYPE_WINDOWS_CHANGED) lastWindowChangeAt = t;
        lastStructuralAt = t;
        structuralCount++;
    }

    private static boolean handle(String line) throws Exception {
        String[] a = line.split(" ");
        switch (a[0]) {
            case "ping": reply("pong".getBytes(StandardCharsets.UTF_8)); return true;
            case "quit": reply("bye".getBytes(StandardCharsets.UTF_8)); return false;
            case "source": fromWindows = a[1].equals("windows"); reply("ok".getBytes(StandardCharsets.UTF_8)); return true;
            case "prefetch": prefetch = Integer.parseInt(a[1]); reply("ok".getBytes(StandardCharsets.UTF_8)); return true;
            case "dump": {
                boolean all = false, fresh = false;
                for (int i = 1; i < a.length; i++) { if (a[i].equals("all")) all = true; if (a[i].equals("fresh")) fresh = true; }
                if (fresh) clearCache();
                reply(dump(all, fresh).getBytes(StandardCharsets.UTF_8));
                return true;
            }
            case "tap": mark(); tap(f(a[1]), f(a[2])); ok(); return true;
            case "swipe": mark(); swipe(f(a[1]), f(a[2]), f(a[3]), f(a[4]), a.length > 5 ? Integer.parseInt(a[5]) : 300); ok(); return true;
            case "key": mark(); key(Integer.parseInt(a[1])); ok(); return true;
            case "text": mark(); typeText(new String(Base64.decode(a[1], Base64.DEFAULT), StandardCharsets.UTF_8)); ok(); return true;
            case "settext": mark(); reply(setText(new String(Base64.decode(a[1], Base64.DEFAULT), StandardCharsets.UTF_8)).getBytes(StandardCharsets.UTF_8)); return true;
            case "settextat": mark(); reply(setTextAt(Math.round(f(a[1])), Math.round(f(a[2])), new String(Base64.decode(a[3], Base64.DEFAULT), StandardCharsets.UTF_8)).getBytes(StandardCharsets.UTF_8)); return true;
            case "scroll": mark(); reply(scroll(a[1]).getBytes(StandardCharsets.UTF_8)); return true;
            case "mark": mark(); ok(); return true;
            case "quiet": { long t = SystemClock.uptimeMillis(); reply(((t - lastStructuralAt) + " " + (t - lastWindowChangeAt) + " " + (lastStructuralAt >= actionAt ? 1 : 0) + " " + structuralCount).getBytes(StandardCharsets.UTF_8)); return true; }
            case "settle": reply(settle(Integer.parseInt(a[1]), Integer.parseInt(a[2]), Integer.parseInt(a[3])).getBytes(StandardCharsets.UTF_8)); return true;
            case "shot": reply(shot(a.length > 1 ? Integer.parseInt(a[1]) : 0, a.length > 2 ? Integer.parseInt(a[2]) : 70)); return true;
            case "events": reply(("structural=" + structuralCount + " textOnly=" + textOnlyCount + " lastStructuralAgo=" + (SystemClock.uptimeMillis() - lastStructuralAt) + " lastEventAgo=" + (SystemClock.uptimeMillis() - lastEventAt)).getBytes(StandardCharsets.UTF_8)); return true;
            default: err("unknown command " + a[0]); return true;
        }
    }

    private static float f(String s) { return Float.parseFloat(s); }
    private static void mark() { actionAt = SystemClock.uptimeMillis(); }

    // ---- reading the screen ---------------------------------------------------------------------------------------

    /**
     * Empties this client's accessibility cache, so the next read asks the app itself. An app that changes its screen
     * without telling accessibility (Uber Lite, 2026-10-16: its ride list was read as the address screen before it) is
     * otherwise served from the cache as it was. Hidden API, by reflection; a failure leaves the cache as it is.
     */
    private static void clearCache() {
        try {
            Class<?> c = Class.forName("android.view.accessibility.AccessibilityInteractionClient");
            Object client = c.getMethod("getInstance").invoke(null);
            try {
                java.lang.reflect.Field f = UiAutomation.class.getDeclaredField("mConnectionId");
                f.setAccessible(true);
                c.getMethod("clearCache", int.class).invoke(client, f.getInt(ua));
            } catch (NoSuchMethodException | NoSuchFieldException e) {
                c.getMethod("clearCache").invoke(client);
            }
        } catch (Throwable t) { /* the cached read below */ }
    }

    private static String dump(boolean all) { return dump(all, false); }

    private static String dump(boolean all, boolean fresh) {
        StringBuilder sb = new StringBuilder(64 * 1024);
        sb.append("<?xml version='1.0' encoding='UTF-8' standalone='yes' ?><hierarchy rotation=\"0\">");
        if (all) {
            List<AccessibilityWindowInfo> windows = ua.getWindows();
            int i = 0;
            for (AccessibilityWindowInfo w : windows) {
                AccessibilityNodeInfo root = w.getRoot();
                if (root == null) continue;
                Rect clip = new Rect();
                w.getBoundsInScreen(clip);
                node(root, i++, sb, clip);
            }
        } else {
            AccessibilityNodeInfo root = null;
            Rect clip = new Rect();
            if (fromWindows && prefetch == 0 && !fresh) {
                // The active window's root through getWindows(): served from the accessibility cache that this client's
                // event stream keeps current (getRootInActiveWindow always goes to the app over binder).
                for (AccessibilityWindowInfo w : ua.getWindows()) {
                    if (!w.isActive()) continue;
                    root = w.getRoot();
                    w.getBoundsInScreen(clip);
                    break;
                }
            }
            // Right after connecting, and for a moment while windows change, there is no active window yet.
            for (long until = SystemClock.uptimeMillis() + 1500; root == null; SystemClock.sleep(15)) {
                root = prefetch != 0 ? rootWith(prefetch) : ua.getRootInActiveWindow();
                if (root == null && SystemClock.uptimeMillis() > until) throw new IllegalStateException("no active window");
                if (root != null) root.getBoundsInScreen(clip);
            }
            node(root, 0, sb, clip);
        }
        sb.append("</hierarchy>");
        return sb.toString();
    }

    private static Method rootWithPrefetch;
    private static AccessibilityNodeInfo rootWith(int strategy) {
        try {
            if (rootWithPrefetch == null) { rootWithPrefetch = UiAutomation.class.getDeclaredMethod("getRootInActiveWindow", int.class); rootWithPrefetch.setAccessible(true); }
            return (AccessibilityNodeInfo) rootWithPrefetch.invoke(ua, strategy);
        } catch (Exception e) { return ua.getRootInActiveWindow(); }
    }

    private static void node(AccessibilityNodeInfo n, int index, StringBuilder sb, Rect clip) {
        Rect r = new Rect();
        n.getBoundsInScreen(r);
        if (!r.intersect(clip)) r.setEmpty();
        sb.append("<node index=\"").append(index).append('"');
        attr(sb, "text", n.getText());
        attr(sb, "resource-id", n.getViewIdResourceName());
        attr(sb, "class", n.getClassName());
        attr(sb, "package", n.getPackageName());
        attr(sb, "content-desc", n.getContentDescription());
        attr(sb, "hint", n.getHintText());   // a field's hint stays when it is filled ("Enter pickup location" under an address)
        bool(sb, "checkable", n.isCheckable());
        bool(sb, "checked", n.isChecked());
        bool(sb, "clickable", n.isClickable());
        bool(sb, "enabled", n.isEnabled());
        bool(sb, "focusable", n.isFocusable());
        bool(sb, "focused", n.isFocused());
        bool(sb, "scrollable", n.isScrollable());
        bool(sb, "long-clickable", n.isLongClickable());
        bool(sb, "password", n.isPassword());
        bool(sb, "selected", n.isSelected());
        sb.append(" bounds=\"[").append(r.left).append(',').append(r.top).append("][").append(r.right).append(',').append(r.bottom).append("]\"");
        int count = n.getChildCount();
        if (count == 0) { sb.append("/>"); return; }
        sb.append('>');
        for (int i = 0; i < count; i++) {
            AccessibilityNodeInfo c = prefetch != 0 ? n.getChild(i, prefetch) : n.getChild(i);
            if (c == null || !c.isVisibleToUser()) continue;
            node(c, i, sb, clip);
        }
        sb.append("</node>");
    }

    private static void bool(StringBuilder sb, String name, boolean v) { sb.append(' ').append(name).append("=\"").append(v).append('"'); }

    private static void attr(StringBuilder sb, String name, CharSequence value) {
        sb.append(' ').append(name).append("=\"");
        if (value != null) {
            for (int i = 0; i < value.length(); i++) {
                char c = value.charAt(i);
                switch (c) {
                    case '&': sb.append("&amp;"); break;
                    case '<': sb.append("&lt;"); break;
                    case '>': sb.append("&gt;"); break;
                    case '"': sb.append("&quot;"); break;
                    case '\'': sb.append("&apos;"); break;
                    default:
                        if (c < 0x20) sb.append("&#").append((int) c).append(';');
                        else sb.append(c);
                }
            }
        }
        sb.append('"');
    }

    // ---- acting --------------------------------------------------------------------------------------------------

    private static void inject(MotionEvent e) { e.setSource(InputDevice.SOURCE_TOUCHSCREEN); ua.injectInputEvent(e, true); e.recycle(); }

    private static void tap(float x, float y) {
        long down = SystemClock.uptimeMillis();
        inject(MotionEvent.obtain(down, down, MotionEvent.ACTION_DOWN, x, y, 0));
        inject(MotionEvent.obtain(down, SystemClock.uptimeMillis(), MotionEvent.ACTION_UP, x, y, 0));
    }

    private static void swipe(float x1, float y1, float x2, float y2, int ms) {
        long down = SystemClock.uptimeMillis();
        inject(MotionEvent.obtain(down, down, MotionEvent.ACTION_DOWN, x1, y1, 0));
        long end = down + Math.max(ms, 1);
        for (long now = SystemClock.uptimeMillis(); now < end; now = SystemClock.uptimeMillis()) {
            float t = (now - down) / (float) ms;
            inject(MotionEvent.obtain(down, now, MotionEvent.ACTION_MOVE, x1 + (x2 - x1) * t, y1 + (y2 - y1) * t, 0));
            SystemClock.sleep(8);
        }
        inject(MotionEvent.obtain(down, SystemClock.uptimeMillis(), MotionEvent.ACTION_MOVE, x2, y2, 0));
        inject(MotionEvent.obtain(down, SystemClock.uptimeMillis(), MotionEvent.ACTION_UP, x2, y2, 0));
    }

    private static void key(int code) {
        long t = SystemClock.uptimeMillis();
        ua.injectInputEvent(new KeyEvent(t, t, KeyEvent.ACTION_DOWN, code, 0, 0, KeyCharacterMap.VIRTUAL_KEYBOARD, 0, 0, InputDevice.SOURCE_KEYBOARD), true);
        ua.injectInputEvent(new KeyEvent(t, SystemClock.uptimeMillis(), KeyEvent.ACTION_UP, code, 0, 0, KeyCharacterMap.VIRTUAL_KEYBOARD, 0, 0, InputDevice.SOURCE_KEYBOARD), true);
    }

    private static void typeText(String text) {
        KeyEvent[] events = KeyCharacterMap.load(KeyCharacterMap.VIRTUAL_KEYBOARD).getEvents(text.toCharArray());
        if (events == null) throw new IllegalArgumentException("cannot type these characters as keys; use settext");
        // Asynchronous except the last event: the dispatcher keeps their order, and the reply waits for the last one.
        for (int i = 0; i < events.length; i++) ua.injectInputEvent(KeyEvent.changeTimeRepeat(events[i], SystemClock.uptimeMillis(), 0), i == events.length - 1);
    }

    /** Puts the text into the focused field (any characters, replaces what is there). */
    private static String setText(String text) {
        AccessibilityNodeInfo root = ua.getRootInActiveWindow();
        AccessibilityNodeInfo field = root == null ? null : root.findFocus(AccessibilityNodeInfo.FOCUS_INPUT);
        if (field == null) throw new IllegalStateException("no focused field");
        Bundle b = new Bundle();
        b.putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, text);
        return field.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, b) ? "set" : "refused";
    }

    /**
     * Puts the text into the field at a place on the screen, found in the accessibility tree: the smallest editable node
     * whose bounds hold the place, focused first so a following enter key reaches it. No tap and no wait for the
     * keyboard. "set", "refused" (the field does not take it), or "nofield" (nothing editable there).
     */
    private static String setTextAt(int x, int y, String text) {
        AccessibilityNodeInfo root = ua.getRootInActiveWindow();
        AccessibilityNodeInfo field = root == null ? null : editableAt(root, x, y, 0);
        if (field == null) return "nofield";
        field.performAction(AccessibilityNodeInfo.ACTION_FOCUS);
        Bundle b = new Bundle();
        b.putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, text);
        return field.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, b) ? "set" : "refused";
    }

    private static AccessibilityNodeInfo editableAt(AccessibilityNodeInfo node, int x, int y, int depth) {
        if (node == null || depth > 60) return null;
        android.graphics.Rect r = new android.graphics.Rect();
        node.getBoundsInScreen(r);
        if (!r.contains(x, y)) return null;
        for (int i = 0; i < node.getChildCount(); i++) {
            AccessibilityNodeInfo hit = editableAt(node.getChild(i), x, y, depth + 1);
            if (hit != null) return hit;
        }
        return node.isEditable() ? node : null;
    }

    /**
     * Scrolls by accessibility action (no fling to wait out): the biggest scrollable thing on the active window that has
     * no scrollable thing inside it (a list, not the collapsing bar around it); if it will not move, the next biggest.
     */
    private static String scroll(String direction) {
        int id;
        switch (direction) {
            case "forward": id = AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_FORWARD.getId(); break;
            case "backward": id = AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_BACKWARD.getId(); break;
            case "down": id = AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_DOWN.getId(); break;
            case "up": id = AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_UP.getId(); break;
            case "left": id = AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_LEFT.getId(); break;
            case "right": id = AccessibilityNodeInfo.AccessibilityAction.ACTION_SCROLL_RIGHT.getId(); break;
            default: throw new IllegalArgumentException("scroll forward|backward|up|down|left|right");
        }
        AccessibilityNodeInfo root = null;
        for (AccessibilityWindowInfo w : ua.getWindows()) if (w.isActive()) { root = w.getRoot(); break; }
        if (root == null) root = ua.getRootInActiveWindow();
        if (root == null) throw new IllegalStateException("no active window");
        java.util.List<AccessibilityNodeInfo> leaves = new java.util.ArrayList<>(), others = new java.util.ArrayList<>();
        collectScrollables(root, leaves, others);
        java.util.Comparator<AccessibilityNodeInfo> byArea = (x, y) -> Long.compare(area(y), area(x));
        leaves.sort(byArea);
        others.sort(byArea);
        leaves.addAll(others);
        for (AccessibilityNodeInfo n : leaves) {
            boolean offered = false;
            for (AccessibilityNodeInfo.AccessibilityAction act : n.getActionList()) if (act.getId() == id) offered = true;
            if (offered && n.performAction(id)) return "scrolled";
        }
        return leaves.isEmpty() ? "none" : "refused";
    }

    private static long area(AccessibilityNodeInfo n) { Rect r = new Rect(); n.getBoundsInScreen(r); return (long) r.width() * r.height(); }

    /** Returns whether n or anything under it is scrollable; scrollables with none under them go to leaves. */
    private static boolean collectScrollables(AccessibilityNodeInfo n, java.util.List<AccessibilityNodeInfo> leaves, java.util.List<AccessibilityNodeInfo> others) {
        boolean below = false;
        for (int i = 0; i < n.getChildCount(); i++) {
            AccessibilityNodeInfo c = n.getChild(i);
            if (c != null && c.isVisibleToUser() && collectScrollables(c, leaves, others)) below = true;
        }
        if (n.isScrollable()) (below ? others : leaves).add(n);
        return below || n.isScrollable();
    }

    // ---- settling ------------------------------------------------------------------------------------------------

    /**
     * After the last action: waits until the screen has reacted (a structural accessibility event: a window or its
     * layout changed, a scroll) and then been quiet for quietMs; or until nothing has happened for noChangeMs; at most
     * maxMs. Text-only changes (a ticking clock) do not count, so screens that never settle still settle here.
     */
    private static String settle(int quietMs, int noChangeMs, int maxMs) {
        long start = actionAt == 0 ? SystemClock.uptimeMillis() : actionAt;
        while (true) {
            long now = SystemClock.uptimeMillis();
            long last = lastStructuralAt;
            boolean reacted = last >= start;
            if (reacted && now - last >= quietMs) return "settled " + (now - start) + " " + structuralCount;
            if (!reacted && now - start >= noChangeMs) return "nochange " + (now - start);
            if (now - start >= maxMs) return "timeout " + (now - start);
            SystemClock.sleep(10);
        }
    }

    // ---- pictures ------------------------------------------------------------------------------------------------

    private static byte[] shot(int side, int quality) {
        Bitmap b = ua.takeScreenshot();
        if (b == null) throw new IllegalStateException("no screenshot");
        int w = b.getWidth(), h = b.getHeight();
        if (side > 0 && Math.max(w, h) > side) {
            float k = side / (float) Math.max(w, h);
            Bitmap s = Bitmap.createScaledBitmap(b, Math.round(w * k), Math.round(h * k), true);
            b.recycle();
            b = s;
        }
        ByteArrayOutputStream out = new ByteArrayOutputStream(256 * 1024);
        b.compress(Bitmap.CompressFormat.JPEG, quality, out);
        b.recycle();
        return out.toByteArray();
    }

    // ---- framing -------------------------------------------------------------------------------------------------

    private static void ok() throws java.io.IOException { reply("ok".getBytes(StandardCharsets.UTF_8)); }

    private static synchronized void reply(byte[] body) {
        try {
            OUT.write(("OK " + body.length + "\n").getBytes(StandardCharsets.US_ASCII));
            OUT.write(body);
            OUT.flush();
        } catch (java.io.IOException e) { System.exit(0); }
    }

    private static synchronized void err(String msg) {
        try {
            OUT.write(("ERR " + String.valueOf(msg).replace('\n', ' ') + "\n").getBytes(StandardCharsets.UTF_8));
            OUT.flush();
        } catch (java.io.IOException e) { System.exit(0); }
    }
}
