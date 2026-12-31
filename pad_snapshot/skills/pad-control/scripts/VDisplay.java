// VDisplay.java — 以 adb shell 身份运行的迷你工具（通过 app_process 加载 dex），
// 不依赖 android.jar：全部用反射调用隐藏 API，所以能在 Termux 里直接 javac + d8 编译。
//
//   create NAME W H DPI   创建一块虚拟屏（SurfaceControl.Builder 无父图层 = 新 display），打印 DISPLAY_ID=<id>，
//                         然后常驻持有它（进程退出 = 虚拟屏销毁）。启动 App：am start --display <id> ...
//   power off             物理面板熄灭（POWER_MODE_OFF）但系统保持唤醒（持有 SCREEN_BRIGHT_WAKE_LOCK），
//                         截图/控件树/点击照常可用，也不会触发锁屏；进程退出自动点亮
//   power on              点亮物理面板
//
// 构建：javac --release 8 VDisplay.java && d8 --output vd.jar --min-api 29 VDisplay.class
// 运行：adb shell "CLASSPATH=/data/local/tmp/vd.jar LD_LIBRARY_PATH=/system/lib64 app_process /system/bin VDisplay create HermesVD 1600 2560 400"
import java.lang.reflect.Constructor;
import java.lang.reflect.Method;

public class VDisplay {
    static Class<?> SC;
    static {
        try { SC = Class.forName("android.view.SurfaceControl"); }
        catch (Exception e) { throw new RuntimeException(e); }
    }

    static void tryCall(String what, Callable c) {
        try { c.run(); System.out.println(what + ": ok"); }
        catch (Throwable t) { System.out.println(what + ": failed - " + t); }
    }
    interface Callable { void run() throws Exception; }

    static Object internalToken() throws Exception {
        return SC.getMethod("getInternalDisplayToken").invoke(null);
    }

    static Class<?> IBINDER;
    static {
        try { IBINDER = Class.forName("android.os.IBinder"); } catch (Exception e) { throw new RuntimeException(e); }
    }

    static void setPowerMode(int mode) throws Exception {
        // Android 17 上签名是 setDisplayPowerMode(IBinder token, int mode)
        SC.getMethod("setDisplayPowerMode", IBINDER, int.class).invoke(null, internalToken(), mode);
    }

    static Object systemContext() throws Exception {
        // app_process 的主线程默认没有 Looper，ActivityThread$H 构造会抛异常；先 prepare
        Class<?> L = Class.forName("android.os.Looper");
        if (L.getMethod("myLooper").invoke(null) == null) {
            try { L.getMethod("prepareMainLooper").invoke(null); }
            catch (Throwable t) { L.getMethod("prepare").invoke(null); }
        }
        Class<?> at = Class.forName("android.app.ActivityThread");
        Object thread = at.getMethod("systemMain").invoke(null);
        return at.getMethod("getSystemContext").invoke(thread);
    }

    static int findVirtualDisplayId() throws Exception {
        Class<?> DMG = Class.forName("android.hardware.display.DisplayManagerGlobal");
        Object dmg = DMG.getMethod("getInstance").invoke(null);
        Method m;
        try { m = DMG.getMethod("getRealDisplayIds"); } catch (NoSuchMethodException e) { m = DMG.getMethod("getDisplayIds"); }
        int id = -1;
        for (int i = 0; i < 25 && id < 0; i++) {
            for (int d : (int[]) m.invoke(dmg)) if (d != 0) id = d;
            if (id < 0) Thread.sleep(200);
        }
        return id;
    }

    static void holdForever() {
        synchronized (VDisplay.class) {
            while (true) {
                try { VDisplay.class.wait(); } catch (InterruptedException ignored) {}
            }
        }
    }

    static void savePng(Object img, int w, int h, String path) throws Exception {
        Object[] planes = (Object[]) img.getClass().getMethod("getPlanes").invoke(img);
        Object plane = planes[0];
        java.nio.ByteBuffer buf = (java.nio.ByteBuffer) plane.getClass().getMethod("getBuffer").invoke(plane);
        int rowStride = (Integer) plane.getClass().getMethod("getRowStride").invoke(plane);
        int pixelStride = (Integer) plane.getClass().getMethod("getPixelStride").invoke(plane);
        if (pixelStride != 4) throw new IllegalStateException("pixelStride=" + pixelStride);
        java.nio.ByteBuffer tight = java.nio.ByteBuffer.allocate(w * h * 4);
        byte[] row = new byte[w * 4];
        for (int y = 0; y < h; y++) {
            buf.position(y * rowStride);
            buf.get(row);
            tight.put(row);
        }
        Class<?> Bitmap = Class.forName("android.graphics.Bitmap");
        Object config = Class.forName("android.graphics.Bitmap$Config").getField("ARGB_8888").get(null);
        Object bmp = Bitmap.getMethod("createBitmap", int.class, int.class, config.getClass()).invoke(null, w, h, config);
        tight.rewind();
        Bitmap.getMethod("copyPixelsFromBuffer", java.nio.Buffer.class).invoke(bmp, tight);
        Object png = Class.forName("android.graphics.Bitmap$CompressFormat").getField("PNG").get(null);
        try (java.io.FileOutputStream fos = new java.io.FileOutputStream(path)) {
            Bitmap.getMethod("compress", png.getClass(), int.class, java.io.OutputStream.class).invoke(bmp, png, 100, fos);
        }
    }

    static boolean hasWindowOn(java.util.List<Object> windows, int displayId) {
        for (Object w : windows) {
            try { if ((Integer) w.getClass().getMethod("getDisplayId").invoke(w) == displayId) return true; }
            catch (Throwable ignored) {}
        }
        return false;
    }

    // ---- 按屏 dump 控件树：用 UiAutomation.getWindows() 自己取指定 display 的窗口根节点，
    //      解决 uiautomator dump 只给"活动窗口"（会被虚拟屏抢走）的问题 ----
    static void esc(StringBuilder sb, String s) {
        if (s == null) return;
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            switch (c) {
                case '&': sb.append("&amp;"); break;
                case '<': sb.append("&lt;"); break;
                case '>': sb.append("&gt;"); break;
                case '"': sb.append("&quot;"); break;
                case '\'': sb.append("&apos;"); break;
                default: if (c >= 0x20) sb.append(c);
            }
        }
    }
    static String attr(Object o, String getter) {
        try { Object v = o.getClass().getMethod(getter).invoke(o); return v == null ? "" : v.toString(); }
        catch (Throwable t) { return ""; }
    }
    static boolean battr(Object o, String getter) {
        try { Object v = o.getClass().getMethod(getter).invoke(o); return Boolean.TRUE.equals(v); }
        catch (Throwable t) { return false; }
    }
    static int[] counter = new int[1];
    static void dumpNode(StringBuilder sb, Object n, int depth) throws Exception {
        if (n == null || depth > 60 || counter[0]++ > 6000) return;
        Class<?> Rect = Class.forName("android.graphics.Rect");
        Object r = Rect.getConstructor().newInstance();
        n.getClass().getMethod("getBoundsInScreen", Rect).invoke(n, r);
        int l = Rect.getField("left").getInt(r), t = Rect.getField("top").getInt(r);
        int rr = Rect.getField("right").getInt(r), b = Rect.getField("bottom").getInt(r);
        sb.append("<node index=\"0\" text=\""); esc(sb, attr(n, "getText"));
        sb.append("\" resource-id=\""); esc(sb, attr(n, "getViewIdResourceName"));
        sb.append("\" class=\""); esc(sb, attr(n, "getClassName"));
        sb.append("\" package=\""); esc(sb, attr(n, "getPackageName"));
        sb.append("\" content-desc=\""); esc(sb, attr(n, "getContentDescription"));
        sb.append("\" checkable=\"").append(battr(n, "isCheckable")).append("\" checked=\"").append(battr(n, "isChecked"));
        sb.append("\" clickable=\"").append(battr(n, "isClickable")).append("\" enabled=\"").append(battr(n, "isEnabled"));
        sb.append("\" focusable=\"").append(battr(n, "isFocusable")).append("\" focused=\"").append(battr(n, "isFocused"));
        sb.append("\" scrollable=\"").append(battr(n, "isScrollable")).append("\" long-clickable=\"").append(battr(n, "isLongClickable"));
        sb.append("\" password=\"").append(battr(n, "isPassword")).append("\" selected=\"").append(battr(n, "isSelected"));
        sb.append("\" visible-to-user=\"").append(battr(n, "isVisibleToUser"));
        sb.append("\" bounds=\"[").append(l).append(',').append(t).append("][").append(rr).append(',').append(b).append("]\"");
        int cnt = (Integer) n.getClass().getMethod("getChildCount").invoke(n);
        if (cnt <= 0) { sb.append("/>\n"); return; }
        sb.append(">\n");
        for (int i = 0; i < cnt; i++) {
            Object c = n.getClass().getMethod("getChild", int.class).invoke(n, i);
            dumpNode(sb, c, depth + 1);
        }
        sb.append("</node>\n");
    }

    public static void main(String[] args) throws Exception {
        String cmd = args.length > 0 ? args[0] : "help";
        if (cmd.equals("create")) {
            final String name = args[1];
            final int w = Integer.parseInt(args[2]), h = Integer.parseInt(args[3]), dpi = Integer.parseInt(args[4]);
            // Android 17 上 SurfaceControl.Builder() 无父图层已不会产生 display，也没有 DisplayControl 类；
            // 改走 DisplayManager.createVirtualDisplay(VirtualDisplayConfig)（shell 有 ADD_TRUSTED_DISPLAY /
            // CAPTURE_VIDEO_OUTPUT / READ_FRAME_BUFFER 权限）。标志位取自 android.hardware.display.DisplayManager：
            // PUBLIC=1, OWN_DISPLAY_GROUP=1<<11, ALWAYS_UNLOCKED=1<<12, SHOULD_SHOW_SYSTEM_DECORATIONS=1<<9, TRUSTED=1<<10
            final int flags = 1 | (1 << 9) | (1 << 10) | (1 << 11) | (1 << 12);
            Object sysCtx = systemContext();
            System.out.println("systemContext ok"); System.out.flush();
            // 系统上下文的包名是 android(uid 1000)，与 shell uid 不符会被拒（"packageName must match the owner uid"），
            // 换成 com.android.shell 的包上下文
            Object ctx = sysCtx.getClass().getMethod("createPackageContext", String.class, int.class)
                    .invoke(sysCtx, "com.android.shell", 3 /*INCLUDE_CODE|IGNORE_SECURITY*/);
            Object dm = ctx.getClass().getMethod("getSystemService", String.class).invoke(ctx, "display");
            System.out.println("displaymanager ok: " + dm); System.out.flush();
            // 用 ImageReader 的 Surface 当虚拟屏的输出，这样 screencap 不支持虚拟屏也能自己拿帧截图
            Class<?> IR = Class.forName("android.media.ImageReader");
            final Object reader = IR.getMethod("newInstance", int.class, int.class, int.class, int.class)
                    .invoke(null, w, h, 1 /*RGBA_8888*/, 3);
            Object surface = IR.getMethod("getSurface").invoke(reader);
            Class<?> VDC = Class.forName("android.hardware.display.VirtualDisplayConfig");
            Class<?> VDCB = Class.forName("android.hardware.display.VirtualDisplayConfig$Builder");
            Object b = VDCB.getConstructor(String.class, int.class, int.class, int.class).newInstance(name, w, h, dpi);
            VDCB.getMethod("setFlags", int.class).invoke(b, flags);
            VDCB.getMethod("setSurface", Class.forName("android.view.Surface")).invoke(b, surface);
            Object cfg = VDCB.getMethod("build").invoke(b);
            System.out.println("config ok"); System.out.flush();
            final Object vd = dm.getClass().getMethod("createVirtualDisplay", VDC).invoke(dm, cfg);
            System.out.println("virtual display ok: " + vd); System.out.flush();
            Object display = vd.getClass().getMethod("getDisplay").invoke(vd);
            int id = (Integer) display.getClass().getMethod("getDisplayId").invoke(display);
            System.out.println("DISPLAY_ID=" + id);
            System.out.flush();
            Runtime.getRuntime().addShutdownHook(new Thread(() -> {
                try { vd.getClass().getMethod("release").invoke(vd); } catch (Throwable ignored) {}
            }));
            // 截图服务：看到 /data/local/tmp/vd_shot 就把最新一帧写成 /data/local/tmp/vd_frame.png
            final Method acquireLatest = IR.getMethod("acquireLatestImage");
            final java.io.File trigger = new java.io.File("/data/local/tmp/vd_shot");
            Object lastImg = null;
            boolean gotFirst = false;
            while (true) {
                Object img = acquireLatest.invoke(reader);
                if (img != null) {
                    if (!gotFirst) { gotFirst = true; System.out.println("first frame acquired"); System.out.flush(); }
                    if (lastImg != null) { try { lastImg.getClass().getMethod("close").invoke(lastImg); } catch (Throwable ignored) {} }
                    lastImg = img;
                }
                if (trigger.exists()) {
                    trigger.delete();
                    System.out.println("trigger seen, haveFrame=" + (lastImg != null)); System.out.flush();
                    if (lastImg != null) {
                        try { savePng(lastImg, w, h, "/data/local/tmp/vd_frame.tmp.png");
                              new java.io.File("/data/local/tmp/vd_frame.tmp.png").renameTo(new java.io.File("/data/local/tmp/vd_frame.png"));
                        } catch (Throwable t) { System.out.println("shot failed: " + t); }
                    }
                }
                Thread.sleep(40);
            }
        } else if (cmd.equals("power")) {
            // Android 17 的 SurfaceControl 已没有 getInternalDisplayToken/setDisplayPowerMode(IBinder) 可用路径，
            // 真正的面板熄灭做不了；"暗屏"改为：亮度压到最低（由 pad_ctl 侧用 cmd display 完成）+ 这里持有亮屏唤醒锁，
            // 系统不休眠、不锁屏，截图/控件树/点击照常。
            boolean off = args[1].equals("off") || args[1].equals("lock");
            if (!off) { System.out.println("no-op (brightness is restored by pad_ctl undark)"); return; }
            Object sysCtx = systemContext();
            Object shellCtx = sysCtx.getClass().getMethod("createPackageContext", String.class, int.class)
                    .invoke(sysCtx, "com.android.shell", 3);
            Object pm = shellCtx.getClass().getMethod("getSystemService", String.class).invoke(shellCtx, "power");
            final Object wl = pm.getClass().getMethod("newWakeLock", int.class, String.class)
                    .invoke(pm, 0x0A /*SCREEN_BRIGHT_WAKE_LOCK*/ | 0x10000000 /*ACQUIRE_CAUSES_WAKEUP*/, "Hermes:DarkScreen");
            wl.getClass().getMethod("acquire").invoke(wl);
            System.out.println("WAKELOCK held (screen-bright), system stays awake");
            System.out.flush();
            Runtime.getRuntime().addShutdownHook(new Thread(() -> {
                try { wl.getClass().getMethod("release").invoke(wl); } catch (Throwable ignored) {}
            }));
            holdForever();
        } else if (cmd.equals("probe")) {
            // 调试：打印与 display 相关的隐藏方法签名
            for (String cn : new String[]{"android.window.DisplayControl", "android.hardware.display.DisplayControl", "android.view.DisplayControl", "android.os.DisplayControl", "android.view.SurfaceControl", "android.view.SurfaceControl$Transaction", "android.hardware.display.DisplayManagerGlobal", "android.hardware.display.DisplayManager"}) {
                System.out.println("== " + cn);
                try {
                    Class<?> c = Class.forName(cn);
                    for (Constructor<?> k : c.getDeclaredConstructors()) System.out.println("  ctor " + k);
                    for (Method m : c.getDeclaredMethods()) {
                        String s = m.toString(), l = s.toLowerCase();
                        if (l.contains("display") || l.contains("token") || l.contains("virtual")) System.out.println("  " + s);
                    }
                } catch (Throwable t) { System.out.println("  ERR " + t); }
            }
        } else if (cmd.equals("dump")) {
            // VDisplay dump <displayId>：把指定 display 上所有可访问窗口的控件树打成 uiautomator 同款 XML
            int targetDisplay = Integer.parseInt(args[1]);
            final Object[] looperRef = new Object[1];
            // AccessibilityInteractionClient 构造时会 new Handler(Looper.getMainLooper())，app_process 主线程必须先 prepare
            {
                Class<?> L = Class.forName("android.os.Looper");
                if (L.getMethod("getMainLooper").invoke(null) == null) {
                    try { L.getMethod("prepareMainLooper").invoke(null); } catch (Throwable t) { L.getMethod("prepare").invoke(null); }
                }
            }
            Class<?> HT = Class.forName("android.os.HandlerThread");
            Object ht = HT.getConstructor(String.class).newInstance("VDDump");
            HT.getMethod("start").invoke(ht);
            Object looper = null;
            for (int i = 0; i < 50 && looper == null; i++) {
                looper = HT.getMethod("getLooper").invoke(ht);
                if (looper == null) Thread.sleep(50);
            }
            System.err.println("looper=" + looper + " alive=" + HT.getMethod("isAlive").invoke(ht)); System.err.flush();
            if (looper == null) {
                // 兜底：自己 prepare 一个 Looper 的线程
                Thread t = new Thread(() -> {
                    try { Class<?> L = Class.forName("android.os.Looper"); L.getMethod("prepare").invoke(null); looperRef[0] = L.getMethod("myLooper").invoke(null); L.getMethod("loop").invoke(null); }
                    catch (Throwable ignored) {}
                });
                t.start();
                for (int i = 0; i < 50 && looperRef[0] == null; i++) Thread.sleep(20);
                looper = looperRef[0];
                System.err.println("fallback looper=" + looper); System.err.flush();
            }
            looperRef[0] = looper;
            // 整个 UiAutomation 流程必须在 HandlerThread 上执行：AccessibilityInteractionClient 发现调用方是主 looper 线程时
            // 会走"同线程"路径依赖主 looper 转消息，而 app_process 主线程不 loop，会卡死
            final Object[] result = new Object[2];
            final java.util.concurrent.CountDownLatch done = new java.util.concurrent.CountDownLatch(1);
            Class<?> H = Class.forName("android.os.Handler");
            Object handler = H.getConstructor(Class.forName("android.os.Looper")).newInstance(looper);
            Runnable job = () -> {
                try {
                    Object conn = Class.forName("android.app.UiAutomationConnection").getConstructor().newInstance();
                    Class<?> UA = Class.forName("android.app.UiAutomation");
                    Object ua = UA.getConstructor(Class.forName("android.os.Looper"), Class.forName("android.app.IUiAutomationConnection")).newInstance(looperRef[0], conn);
                    UA.getMethod("connect", int.class).invoke(ua, 1 /*FLAG_DONT_SUPPRESS_ACCESSIBILITY_SERVICES*/);
                    Class<?> ASI = Class.forName("android.accessibilityservice.AccessibilityServiceInfo");
                    Object info = UA.getMethod("getServiceInfo").invoke(ua);
                    java.lang.reflect.Field ff = ASI.getField("flags");
                    ff.setInt(info, ff.getInt(info) | 0x40 /*RETRIEVE_INTERACTIVE_WINDOWS*/ | 0x10 /*REPORT_VIEW_IDS*/ | 0x02 /*INCLUDE_NOT_IMPORTANT_VIEWS*/);
                    UA.getMethod("setServiceInfo", ASI).invoke(ua, info);
                    Thread.sleep(300);
                    @SuppressWarnings("unchecked") java.util.List<Object> windows = (java.util.List<Object>) UA.getMethod("getWindows").invoke(ua);
                    // 窗口列表靠 TYPE_WINDOWS_CHANGED 事件填充，刚连上可能还没拿到目标屏的窗口，最多再等 3 秒
                    for (int tries = 0; tries < 5 && !hasWindowOn(windows, targetDisplay); tries++) {
                        Thread.sleep(200);
                        windows = (java.util.List<Object>) UA.getMethod("getWindows").invoke(ua);
                    }
                    System.err.println("windows total=" + windows.size());
                    StringBuilder sb = new StringBuilder("<?xml version='1.0' encoding='UTF-8' standalone='yes' ?>\n<hierarchy rotation=\"0\">\n");
                    counter[0] = 0;
                    int nwin = 0;
                    for (Object w : windows) {
                        int did = (Integer) w.getClass().getMethod("getDisplayId").invoke(w);
                        if (did != targetDisplay) continue;
                        Object root = w.getClass().getMethod("getRoot").invoke(w);
                        if (root == null) continue;
                        nwin++;
                        dumpNode(sb, root, 0);
                    }
                    // 活动窗口也补进来（锁屏 NotificationShade / 虚拟屏窗口不在 getWindows() 里），用窗口 id 去重，displayId 靠 dumpsys 核对
                    try {
                        Object ar = UA.getMethod("getRootInActiveWindow").invoke(ua);
                        if (ar != null) {
                            int awid = (Integer) ar.getClass().getMethod("getWindowId").invoke(ar);
                            boolean dup = false;
                            for (Object w : windows) {
                                try { if ((Integer) w.getClass().getMethod("getId").invoke(w) == awid) { dup = true; break; } } catch (Throwable ignored) {}
                            }
                            if (!dup) {
                                java.io.BufferedReader br = new java.io.BufferedReader(new java.io.InputStreamReader(
                                        new java.lang.ProcessBuilder("dumpsys", "accessibility").start().getInputStream()));
                                String line; int adid = -1;
                                while ((line = br.readLine()) != null) {
                                    if (line.contains("A11yWindow[") && line.contains("id=" + awid + ",")) {
                                        java.util.regex.Matcher mm = java.util.regex.Pattern.compile("displayId=(\\d+)").matcher(line);
                                        if (mm.find()) adid = Integer.parseInt(mm.group(1));
                                        break;
                                    }
                                }
                                br.close();
                                System.err.println("active window id=" + awid + " displayId=" + adid);
                                if (adid == targetDisplay) { nwin++; dumpNode(sb, ar, 0); }
                            }
                        }
                    } catch (Throwable t) { System.err.println("active window check failed: " + t); }
                    sb.append("</hierarchy>\n");
                    UA.getMethod("disconnect").invoke(ua);
                    result[0] = sb.toString(); result[1] = nwin;
                } catch (Throwable t) { result[1] = t; }
                done.countDown();
            };
            H.getMethod("post", Runnable.class).invoke(handler, job);
            done.await(20, java.util.concurrent.TimeUnit.SECONDS);
            if (result[1] instanceof Throwable) throw result[1] instanceof Exception ? (Exception) result[1] : new RuntimeException((Throwable) result[1]);
            System.out.print((String) result[0]); System.out.flush();
            System.err.println("windows=" + result[1] + " nodes=" + counter[0]);
            System.err.flush();
            System.exit(0);   // HandlerThread 不是 daemon，不主动退出 adb shell 会一直挂着
        } else {
            System.out.println("usage: create NAME W H DPI | power off|on | probe | dump <displayId>");
        }
    }
}
