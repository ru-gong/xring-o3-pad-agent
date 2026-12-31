#!/data/data/com.termux/files/usr/bin/python3
import argparse, collections, hashlib, io, json, os, random, re, subprocess, sys, time
import xml.etree.ElementTree as ET
from PIL import Image, ImageStat

PREFIX = "/data/data/com.termux/files/usr"
os.environ.setdefault("TMPDIR", f"{PREFIX}/tmp")
os.environ["PATH"] = f"{PREFIX}/bin:" + os.environ.get("PATH", "")

BOUNDS_RE = re.compile(r"\[(\d+),(\d+)\]\[(\d+),(\d+)\]")
MAX_ITEMS = 255   # 单次读屏最多喂给模型的节点数（typesafe 的 Choice 上限也是 255）
_OCR_ENGINE = None

def get_ocr_engine():
    global _OCR_ENGINE
    if _OCR_ENGINE is None:
        from rapidocr_onnxruntime import RapidOCR
        _OCR_ENGINE = RapidOCR()
    return _OCR_ENGINE

def _adb_devices():
    out = subprocess.check_output(["adb", "devices"], stderr=subprocess.STDOUT, timeout=5).decode("utf-8", errors="ignore")
    devs, all_tr = [], []
    for line in out.splitlines()[1:]:
        parts = line.strip().split()
        if len(parts) >= 2:
            all_tr.append(parts[0])
            if parts[1] == "device":
                devs.append(parts[0])
    return devs, all_tr

def _tls_speaks_tls(port, timeout=1.0):
    """用 TLS ClientHello 探测端口是否讲 TLS（adbd 无线调试是 TLS 服务）。
    WRONG_VERSION_NUMBER 表示对方回的是明文（sshd/http 等），可直接跳过。"""
    import socket, ssl
    try:
        s = socket.create_connection(("127.0.0.1", port), timeout=timeout)
    except Exception:
        return False
    try:
        ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
        ctx.check_hostname = False
        ctx.verify_mode = ssl.CERT_NONE
        ctx.wrap_socket(s)
        return True
    except ssl.SSLError as e:
        return "WRONG_VERSION" not in str(e)
    except Exception:
        return False
    finally:
        try:
            s.close()
        except Exception:
            pass

def discover_loopback_adb(scan_timeout=0.6, connect_timeout=8):
    """扫描本机回环端口，自动找到已配对的无线调试 adbd 并连接。
    只用 127.0.0.1，不依赖局域网 IP；端口每次重开无线调试/重启后会变，这里自动发现。
    返回已连接的 serial，失败返回 None。"""
    import socket, concurrent.futures
    def probe(port):
        try:
            s = socket.create_connection(("127.0.0.1", port), timeout=scan_timeout)
            s.close()
            return port
        except Exception:
            return None
    open_ports = []
    with concurrent.futures.ThreadPoolExecutor(max_workers=256) as ex:
        for r in ex.map(probe, range(1024, 65536)):
            if r:
                open_ports.append(r)
    # 5037=adb server, 8022=termux sshd；再用 TLS 探测剔除明文端口
    candidates = [p for p in open_ports if p not in (5037, 8022)]
    with concurrent.futures.ThreadPoolExecutor(max_workers=16) as ex:
        tls_flags = list(ex.map(_tls_speaks_tls, candidates))
    candidates = [p for p, ok in zip(candidates, tls_flags) if ok]
    found = None
    for p in sorted(candidates, reverse=True):
        try:
            subprocess.run(["adb", "connect", f"127.0.0.1:{p}"], capture_output=True, text=True, timeout=connect_timeout)
        except Exception:
            pass
        devs, _ = _adb_devices()
        for d in devs:
            if d.endswith(f":{p}"):
                found = d
                break
        if found:
            break
    # 清掉探测过程中留下的 offline transport，避免 adb -s 歧义
    _, all_tr = _adb_devices()
    for t in all_tr:
        if t != found:
            try:
                subprocess.run(["adb", "disconnect", t], capture_output=True, timeout=5)
            except Exception:
                pass
    return found

PIN_SCRIPT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "pin_shortcut.sh")
KB_PROXY_BIN = os.path.join(os.path.dirname(os.path.abspath(__file__)), "kb_proxy")

def _adb_run(serial, *args, timeout=8):
    return subprocess.run(["adb", "-s", serial] + list(args), capture_output=True, timeout=timeout)

def ensure_shortcut_pin(serial):
    """确保设备端两个 shell 身份的常驻进程在跑（重启后会没，自动重连时顺手拉起）：
    1) pin_shortcut.sh：HyperOS 每次亮屏会把 is_custom_shortcut_effective 写回 1（系统吞掉 Win/Meta、Alt+Tab），守护负责改回 0，
       UU 远程/Moonlight 等远控时按键才能透传。
    2) kb_proxy：抓取实体键盘并用 uinput 重建同名虚拟键盘，UU 远程在前台时把 Alt↔Win 对调，使位置对应 Mac 的 ⌘/⌥。
    两者都幂等：已在跑就跳过。"""
    # pgrep 用 [p]in / [k]b 技巧，避免匹配到 adb shell 自身的 sh -c 命令行
    try:
        r = _adb_run(serial, "shell", "pgrep -f '[p]in_shortcut.sh'")
        if not (r.returncode == 0 and r.stdout.strip()):
            _adb_run(serial, "push", PIN_SCRIPT, "/data/local/tmp/pin_shortcut.sh", timeout=20)
            _adb_run(serial, "shell", "chmod 755 /data/local/tmp/pin_shortcut.sh")
            _adb_run(serial, "shell", "setsid nohup sh /data/local/tmp/pin_shortcut.sh >/dev/null 2>&1 </dev/null &")
    except Exception:
        pass
    try:
        r = _adb_run(serial, "shell", "pgrep -x kb_proxy")
        if not (r.returncode == 0 and r.stdout.strip()):
            _adb_run(serial, "push", KB_PROXY_BIN, "/data/local/tmp/kb_proxy", timeout=20)
            _adb_run(serial, "shell", "chmod 755 /data/local/tmp/kb_proxy")
            _adb_run(serial, "shell", "setsid nohup /data/local/tmp/kb_proxy >/dev/null 2>&1 </dev/null &")
    except Exception:
        pass

def resolve_serial(explicit_serial=None):
    if explicit_serial:
        return explicit_serial
    env_s = os.environ.get("ANDROID_SERIAL")
    if env_s:
        return env_s
    devs, all_tr = _adb_devices()
    if not devs:
        # 没有在线设备：先清掉 offline 的旧 transport，再自动扫描回环端口重连
        for t in all_tr:
            try:
                subprocess.run(["adb", "disconnect", t], capture_output=True, timeout=5)
            except Exception:
                pass
        found = None
        try:
            found = discover_loopback_adb()
        except Exception:
            found = None
        if not found:
            raise RuntimeError("未检测到本机无线 ADB 设备（已自动扫描回环端口仍未找到）。请确认 开发者选项 → 无线调试 已开启，然后重试。")
        ensure_shortcut_pin(found)
        return found
    for d in devs:
        if d.startswith("127.0.0.1:") or d.startswith("localhost:"):
            return d
    return devs[0]

def adb_bytes(args, timeout=10, serial=None):
    target = resolve_serial(serial)
    cmd = ["adb", "-s", target] + args
    return subprocess.check_output(cmd, stderr=subprocess.STDOUT, timeout=timeout)

def parse_bounds(b_str):
    m = BOUNDS_RE.match(b_str or "")
    return tuple(map(int, m.groups())) if m else None

def grab_screenshot(display_id=None, serial=None):
    if display_id is not None and int(display_id) != 0:
        # screencap 不支持虚拟屏，走 VDisplay 自带的 ImageReader 截图服务
        return vd_grab(serial=serial), False
    cmd = ["exec-out", "screencap", "-p"]
    raw = adb_bytes(cmd, timeout=8, serial=serial)
    img = Image.open(io.BytesIO(raw)).convert("RGB")
    # 抽样检查像素均值，均值极低代表命中 FLAG_SECURE 安全黑屏（支付密码/银行核身）
    mean_luma = sum(ImageStat.Stat(img).mean) / 3.0
    return img, (mean_luma < 3.0)

def kill_matching(pattern, serial=None):
    """只杀设备端 USER=shell 且命令行匹配 pattern 的进程。
    不能用 `pkill -f`：Hermes 自己的 bash 包装进程整条命令行都含模式文本，pkill 会去杀它并报 EPERM/137。"""
    pat = "[" + pattern[0] + "]" + pattern[1:]   # [V]Display 式技巧，避免匹配到这条 ps|grep 自己的 sh -c
    try:
        out = adb_bytes(["shell", "ps -A -o PID,USER,ARGS | grep -E '%s' | grep -w shell | awk '{print $1}'" % pat], timeout=5, serial=serial).decode(errors="ignore")
    except Exception:
        return []
    pids = [p.strip() for p in out.split() if p.strip().isdigit()]
    for p in pids:
        try:
            subprocess.run(["adb", "-s", resolve_serial(serial), "shell", "kill", "-9", p], capture_output=True, timeout=5)
        except Exception:
            pass
    return pids

# ---------------- 虚拟屏（VDisplay.java，app_process + DisplayManager.createVirtualDisplay） ----------------
VD_JAR = os.path.join(os.path.dirname(os.path.abspath(__file__)), "vd.jar")
VD_LOG = "/data/local/tmp/vd.log"
VD_SHOT = "/data/local/tmp/vd_shot"
VD_FRAME = "/data/local/tmp/vd_frame.png"

def vd_process_running(serial=None):
    try:
        r = adb_bytes(["shell", "pgrep -f '[V]Display create'"], timeout=5, serial=serial).decode(errors="ignore").strip()
        return bool(r)
    except Exception:
        return False

def vd_display_alive(display_id, serial=None):
    try:
        out = adb_bytes(["shell", "dumpsys", "display"], timeout=10, serial=serial).decode(errors="ignore")
        return f"mDisplayId= {int(display_id)}" in out
    except Exception:
        return False

def ensure_virtual_display(serial=None, w=2272, h=3408, dpi=400, wait=10):
    """确保 HermesVD 虚拟屏常驻进程在跑并返回 displayId。screencap 不支持它，截图走 vd_grab。"""
    target = resolve_serial(serial)
    display_id = None
    if vd_process_running(target):
        try:
            log = adb_bytes(["shell", "cat", VD_LOG], timeout=5, serial=target).decode(errors="ignore")
            m = re.findall(r"DISPLAY_ID=(\d+)", log)
            if m:
                display_id = int(m[-1])
        except Exception:
            display_id = None
        if display_id is not None and not vd_display_alive(display_id, target):
            kill_matching("VDisplay create", target)
            display_id = None
    if display_id is None:
        adb_bytes(["push", VD_JAR, "/data/local/tmp/vd.jar"], timeout=20, serial=target)
        adb_bytes(["shell", "rm -f " + VD_LOG], timeout=5, serial=target)
        adb_bytes(["shell", "setsid nohup sh -c 'CLASSPATH=/data/local/tmp/vd.jar LD_LIBRARY_PATH=/system/lib64 exec app_process /system/bin VDisplay create HermesVD %d %d %d' > %s 2>&1 </dev/null &" % (w, h, dpi, VD_LOG)], timeout=8, serial=target)
        t0 = time.time()
        while time.time() - t0 < wait:
            time.sleep(0.5)
            try:
                log = adb_bytes(["shell", "cat", VD_LOG], timeout=5, serial=target).decode(errors="ignore")
                m = re.findall(r"DISPLAY_ID=(\d+)", log)
                if m:
                    display_id = int(m[-1]); break
            except Exception:
                pass
    if display_id is None:
        raise RuntimeError("虚拟屏创建失败，查看 /data/local/tmp/vd.log")
    return display_id

def vd_grab(serial=None):
    """通过 VDisplay 的触发文件拿一帧 PNG（ImageReader 渲染的虚拟屏画面）"""
    adb_bytes(["shell", "rm -f " + VD_FRAME + " " + VD_SHOT + "; touch " + VD_SHOT], timeout=5, serial=serial)
    t0 = time.time()
    while time.time() - t0 < 6:
        time.sleep(0.25)
        try:
            raw = adb_bytes(["exec-out", "cat", VD_FRAME], timeout=6, serial=serial)
            if raw[:8] == b"\x89PNG\r\n\x1a\n":
                return Image.open(io.BytesIO(raw)).convert("RGB")
        except Exception:
            pass
    raise RuntimeError("虚拟屏截图超时（VDisplay 进程在跑吗？）")

def vd_dump_tree(display_id, serial=None):
    """按屏取控件树 XML（uiautomator 同款格式）。`VDisplay dump <displayId>`：
    主屏走 UiAutomation.getWindows() 全量窗口；虚拟屏走"活动窗口 + dumpsys accessibility 校验"路径，
    所以虚拟屏必须持有焦点（触摸哪个屏焦点就到哪个屏），调用方在拿到空树时可先点一下虚拟屏再重试。"""
    target = resolve_serial(serial)
    adb_bytes(["push", VD_JAR, "/data/local/tmp/vd.jar"], timeout=20, serial=target)
    out = adb_bytes(["shell", "CLASSPATH=/data/local/tmp/vd.jar LD_LIBRARY_PATH=/system/lib64 app_process /system/bin VDisplay dump %d" % int(display_id)], timeout=20, serial=target)
    return out.decode("utf-8", errors="ignore")

# ---------------- 主动解锁（PIN 存在 Termux 私有文件，永不进对话） ----------------
PIN_FILE = os.path.expanduser("~/.hermes/secrets/pad_pin")

def read_pin():
    try:
        with open(PIN_FILE, "r") as f:
            return f.read().strip()
    except Exception:
        return ""

def keyguard_showing(serial=None):
    out = adb_bytes(["shell", "dumpsys window"], timeout=8, serial=serial).decode("utf-8", errors="ignore")
    m = re.search(r"isKeyguardShowing=(true|false)", out)
    return bool(m and m.group(1) == "true")

def current_display_size(serial=None):
    """主屏当前（含旋转）尺寸，用于 swipe 坐标"""
    out = adb_bytes(["shell", "dumpsys window displays"], timeout=8, serial=serial).decode("utf-8", errors="ignore")
    m = re.search(r"Display: mDisplayId=0.*?cur=(\d+)x(\d+)", out, re.S)
    if m:
        return int(m.group(1)), int(m.group(2))
    return 2272, 3408

def keyguard_view_tree(serial=None):
    """解析 `dumpsys activity service com.android.systemui` 的锁屏视图树（View.toString 带 parent 相对坐标），
    按缩进层级累加成绝对坐标。只取第一份 keyguard_bouncer_container 子树（dump 里有两份）。"""
    out = adb_bytes(["shell", "dumpsys activity service com.android.systemui"], timeout=15, serial=serial).decode("utf-8", errors="ignore")
    pat = re.compile(r"^(\s*)([\w.$]+)\{[0-9a-f]+ ([VIG]\S*)\s+(\S+)\s+(\d+),(\d+)-(\d+),(\d+)(?:\s+#[0-9a-f]+)?\s*(?:app:id/([^\s}]+))?\}")
    stack, nodes, started = [], [], False
    for line in out.splitlines():
        m = pat.match(line)
        if not m:
            continue
        indent = len(m.group(1)); l, t, r, b = map(int, m.group(5, 6, 7, 8)); rid = m.group(9) or ""
        if rid == "keyguard_bouncer_container":
            if started:
                break
            started, stack = True, []
        if not started:
            continue
        while stack and stack[-1][0] >= indent:
            stack.pop()
        pl = sum(x[1] for x in stack); pt = sum(x[2] for x in stack)
        nodes.append({"cls": m.group(2).split(".")[-1], "rid": rid, "flags": m.group(3),
                      "bounds": (pl + l, pt + t, pl + r, pt + b), "center": ((pl + l + pl + r) // 2, (pt + t + pt + b) // 2)})
        stack.append((indent, l, t))
    return nodes

def keyguard_pin_pad_keys(serial=None):
    """PIN 盘数字键绝对中心坐标 {digit: (x, y)}；PIN 盘没弹出来时返回 {}"""
    keys = {}
    for n in keyguard_view_tree(serial):
        if re.fullmatch(r"key\d", n["rid"]):
            keys[n["rid"][3]] = n["center"]
    return keys

def keyguard_view_bounds(serial, rid):
    for n in keyguard_view_tree(serial):
        if n["rid"] == rid:
            return n["bounds"]
    return None

def unlock_device(serial=None):
    """亮屏 → 必要时上滑唤出 PIN 盘 → 点 PIN 输入框 → input text 输 PIN → 回车 → 校验。
    PIN 来自 ~/.hermes/secrets/pad_pin（用户自己写入，脚本只读，不打印）。"""
    target = resolve_serial(serial)
    adb_bytes(["shell", "input keyevent KEYCODE_WAKEUP"], timeout=5, serial=target)
    time.sleep(0.9)
    if not keyguard_showing(target):
        return {"unlocked": True, "method": "already-unlocked"}
    w, h = current_display_size(target)
    # HyperOS 锁屏必须"从底边快速上滑"才会弹出 PIN 盘（中部慢滑无效），用 mBouncerVisible 核对
    def bouncer_visible():
        out = adb_bytes(["shell", "dumpsys activity service com.android.systemui"], timeout=8, serial=target).decode("utf-8", errors="ignore")
        m = re.search(r"mBouncerVisible=(true|false)", out)
        return bool(m and m.group(1) == "true")
    for attempt in range(3):
        adb_bytes(["shell", "input swipe %d %d %d %d 250" % (w // 2, h - 30, w // 2, int(h * 0.22))], timeout=5, serial=target)
        time.sleep(1.0)
        if not keyguard_showing(target):
            return {"unlocked": True, "method": "swipe"}          # 无安全锁或仍在宽限期
        if bouncer_visible():
            break
    else:
        return {"unlocked": False, "method": "no-bouncer", "reason": "上滑后 PIN 盘未出现"}
    # 输 PIN：直接点锁屏 PIN 盘（和真人一样，键盘注入会被锁屏丢弃）。
    # PIN 盘按钮坐标从 SystemUI 视图树里取：NumPadKey 的 app:id/key0..key9 + 各级父容器偏移累加成绝对坐标。
    pin = read_pin()
    if not pin:
        return {"unlocked": False, "method": "none", "reason": "锁屏需要 PIN，但未配置 ~/.hermes/secrets/pad_pin（请用户自己在 Termux 写入，不要发到对话里）"}
    keys = keyguard_pin_pad_keys(target)
    method = "pin+pad-tap"
    if keys:
        for ch in pin:
            if ch in keys:
                human_tap(keys[ch][0], keys[ch][1], 0, target)
                time.sleep(0.28)
        time.sleep(1.0)
        if not keyguard_showing(target):
            return {"unlocked": True, "method": method}
        return {"unlocked": False, "method": method, "reason": "已按 PIN 盘输入但仍在锁屏（PIN 错或被拒），不再重试"}
    # 兜底：点 pinEntry 聚焦后用 kb_proxy 虚拟键盘打（PIN 经 stdin 写文件，不进命令行），再不行 input text
    tapped = False
    try:
        pe = keyguard_view_bounds(target, "pinEntry")
        if pe:
            human_tap((pe[0] + pe[2]) // 2, (pe[1] + pe[3]) // 2, 0, target); tapped = True; time.sleep(0.4)
    except Exception:
        pass
    method = "pin"
    try:
        subprocess.run(["adb", "-s", target, "shell", "rm -f /data/local/tmp/kb_type; cat > /data/local/tmp/kb_type"], input=(pin + "\n").encode(), capture_output=True, timeout=6)
        t0 = time.time()
        while time.time() - t0 < 2.0 and subprocess.run(["adb", "-s", target, "shell", "test -e /data/local/tmp/kb_type"], capture_output=True, timeout=4).returncode == 0:
            time.sleep(0.2)
        if subprocess.run(["adb", "-s", target, "shell", "test -e /data/local/tmp/kb_type"], capture_output=True, timeout=4).returncode != 0:
            method = "pin+kb_proxy"   # 文件被 kb_proxy 消费 = 已从虚拟键盘打出
        else:
            adb_bytes(["shell", "rm -f /data/local/tmp/kb_type"], timeout=4, serial=target)
            adb_bytes(["shell", "input text " + pin], timeout=6, serial=target)
            method = "pin+input"
    except Exception:
        adb_bytes(["shell", "input text " + pin], timeout=6, serial=target)
        method = "pin+input"
    adb_bytes(["shell", "input keyevent KEYCODE_ENTER"], timeout=5, serial=target)
    time.sleep(1.2)
    ok = not keyguard_showing(target)
    return {"unlocked": ok, "method": method + ("+focusTap" if tapped else "")}

def run_ocr_on_box(img, box=None):
    engine = get_ocr_engine()
    sub = img.crop(box) if box else img
    buf = io.BytesIO()
    sub.save(buf, format="PNG")
    res, _ = engine(buf.getvalue())
    if not res:
        return []
    ox, oy = (box[0], box[1]) if box else (0, 0)
    items = []
    for pts, text, score in res:
        if float(score) < 0.5:
            continue
        xs = [int(p[0]) + ox for p in pts]
        ys = [int(p[1]) + oy for p in pts]
        items.append({"text": text, "bounds": [min(xs), min(ys), max(xs), max(ys)]})
    return items

def dump_screen(with_img_ocr=False, display_id=None, serial=None, compact=False, max_items=MAX_ITEMS, brief=False):
    # 1. 控件树：统一走 VDisplay dump（按 displayId 取窗口，不会被虚拟屏/主屏互相抢"活动窗口"）；
    #    主屏失败再退回 uiautomator dump；虚拟屏空树时先给它焦点（触摸哪个屏焦点就到哪个屏）再试一次，
    #    仍为空则降级 OCR
    def extract_xml(text_out):
        s, e = text_out.find("<?xml"), text_out.rfind("</hierarchy>")
        return text_out[s : e + len("</hierarchy>")] if (s != -1 and e != -1) else ""

    vd_mode = display_id is not None and int(display_id) != 0
    # 主屏：锁屏时主动解锁（需用户事先把 PIN 写入 ~/.hermes/secrets/pad_pin）；解不开就熔断，不盲操作
    if not vd_mode and keyguard_showing(serial):
        res = unlock_device(serial)
        if not res.get("unlocked"):
            return {"status": "HUMAN_REQUIRED", "reason": "设备处于锁屏且无法自动解锁（" + str(res.get("reason", res.get("method"))) + "），请用户手动解锁"}
    raw_xml = ""
    try:
        raw_xml = extract_xml(vd_dump_tree(int(display_id or 0), serial))
    except Exception:
        raw_xml = ""
    if not raw_xml and vd_mode:
        try:
            adb_bytes(["shell", "input -d %d tap 10 40" % int(display_id)], timeout=5, serial=serial)   # 状态栏左上角，无副作用，仅给焦点
            time.sleep(0.6)
            raw_xml = extract_xml(vd_dump_tree(int(display_id), serial))
        except Exception:
            raw_xml = ""
    if not raw_xml and not vd_mode:
        try:
            raw_xml = extract_xml(adb_bytes(["exec-out", "uiautomator", "dump", "--compressed", "/dev/tty"], timeout=6, serial=serial).decode("utf-8", errors="ignore"))
        except Exception:
            raw_xml = ""

    nodes = []
    pkg_counts = collections.Counter()
    if raw_xml:
        root = ET.fromstring(raw_xml)
        for el in root.iter("node"):
            pkg = el.attrib.get("package", "")
            if pkg and pkg != "com.android.systemui":
                pkg_counts[pkg] += 1
            b = parse_bounds(el.attrib.get("bounds", ""))
            if not b or (b[2] - b[0] <= 2) or (b[3] - b[1] <= 2):
                continue
            txt = (el.attrib.get("text") or "").strip()
            desc = (el.attrib.get("content-desc") or "").strip()
            rid = (el.attrib.get("resource-id") or "").split("/")[-1]
            clk = el.attrib.get("clickable") == "true"
            cls = (el.attrib.get("class") or "").split(".")[-1]
            # 微信 clickable 属性常失真为 false，只要含文字/描述/ImageView/View 均保留
            is_wechat = (pkg == "com.tencent.mm")
            if clk or txt or desc or (is_wechat and cls in ("ImageView", "View")):
                nodes.append({
                    "id": len(nodes) + 1, "cls": cls, "rid": rid,
                    "text": txt, "desc": desc, "clickable": clk,
                    "bounds": list(b), "center": [(b[0] + b[2]) // 2, (b[1] + b[3]) // 2]
                })

    pkg_name = pkg_counts.most_common(1)[0][0] if pkg_counts else ("com.android.systemui" if raw_xml else "")

    # 2. 空树/毒树嗅探：可交互有效节点过少（如小程序/H5/动态画面），自动降级全屏 OCR
    labeled = [n for n in nodes if n["text"] or n["desc"]]
    # 紧凑模式：丢掉没有文字/描述的纯布局节点（FrameLayout/ViewGroup 等），只留有标签的节点、
    # 图片/开关/输入类控件和可点的小控件。参考 typesafe-computer-use 的 perception：先 AX 控件、OCR 补充，
    # 合并后按阅读序截断到有限条数，减少喂给模型的 token
    if compact:
        keep_cls = ("ImageView", "ImageButton", "Switch", "CheckBox", "RadioButton", "EditText", "Button", "ToggleButton", "SeekBar", "WebView")
        compacted = []
        for n in nodes:
            if n["text"] or n["desc"]:
                compacted.append(n)
            elif n["cls"] in keep_cls or (n.get("clickable") and (n["bounds"][2] - n["bounds"][0]) * (n["bounds"][3] - n["bounds"][1]) <= 400 * 400):
                compacted.append(n)
        nodes = compacted
    nodes = nodes[:max_items]
    labeled = [n for n in nodes if n["text"] or n["desc"]]
    if len(nodes) < 4 or (len(nodes) >= 6 and len(labeled) == 0):
        img, is_secure = grab_screenshot(display_id, serial=serial)
        if is_secure:
            return {"status": "HUMAN_REQUIRED", "reason": "检测到 FLAG_SECURE 安全黑屏（密码或支付页），请暂停自动化并提示用户手动确认"}
        ocr_items = run_ocr_on_box(img)[:max_items]
        nodes = [{
            "id": i + 1, "cls": "OCRText", "text": it["text"],
            "bounds": it["bounds"],
            "center": [(it["bounds"][0] + it["bounds"][2]) // 2, (it["bounds"][1] + it["bounds"][3]) // 2]
        } for i, it in enumerate(ocr_items)]
        mode = "ocr_fallback"
    else:
        mode = "a11y_tree"
        if with_img_ocr:
            img, is_secure = grab_screenshot(display_id, serial=serial)
            if not is_secure:
                for n in nodes:
                    if n["cls"] == "ImageView" and not n["text"] and (n["bounds"][2] - n["bounds"][0] > 120):
                        ocr_sub = run_ocr_on_box(img, tuple(n["bounds"]))
                        if ocr_sub:
                            n["ocr_text"] = " | ".join(x["text"] for x in ocr_sub)

    digest = hashlib.md5(json.dumps(nodes, ensure_ascii=False).encode()).hexdigest()[:12]
    out = {"status": "OK", "mode": mode, "package": pkg_name, "screen_hash": digest, "node_count": len(nodes), "nodes": nodes}
    if brief:
        # 精简格式：每个节点 [id, 类名, 文字|描述, cx, cy, "C"=可点] ，比完整 JSON 省 ~60% token
        out["legend"] = "[id, cls, text|desc, cx, cy, 'C'=clickable]"
        out["nodes"] = [[n["id"], n["cls"], (n.get("text") or n.get("desc") or "")[:80], n["center"][0], n["center"][1]] + (["C"] if n.get("clickable") else []) for n in nodes]
    return out

def human_tap(x, y, display_id=None, serial=None):
    # 加入微随机坐标抖动与随机按压时长，规避超级 App 固定坐标虚拟点击风控
    jx = max(1, x + random.randint(-6, 6))
    jy = max(1, y + random.randint(-6, 6))
    dur = random.randint(55, 115)
    cmd = ["shell", "input"]
    if display_id is not None:
        cmd.extend(["-d", str(display_id)])
    cmd.extend(["swipe", str(jx), str(jy), str(jx + random.randint(-2, 2)), str(jy + random.randint(-2, 2)), str(dur)])
    adb_bytes(cmd, serial=serial)

def input_chinese(text, display_id=None, serial=None):
    subprocess.run(["termux-clipboard-set", text], check=True, timeout=6)
    time.sleep(0.1)
    cmd = ["shell", "input"]
    if display_id is not None:
        cmd.extend(["-d", str(display_id)])
    cmd.extend(["keyevent", "279"])  # KEYCODE_PASTE 极速粘贴中文
    adb_bytes(cmd, serial=serial)

if __name__ == "__main__":
    ap = argparse.ArgumentParser()
    ap.add_argument("action", choices=["inspect", "tap", "swipe", "paste", "key", "intent", "clipboard", "vd", "vd-off", "dark", "undark", "unlock", "lock", "keyguard"])
    ap.add_argument("--x", type=int); ap.add_argument("--y", type=int)
    ap.add_argument("--x2", type=int); ap.add_argument("--y2", type=int)
    ap.add_argument("--dur", type=int, default=320)
    ap.add_argument("--text", type=str); ap.add_argument("--uri", type=str)
    ap.add_argument("--keycode", type=str)
    ap.add_argument("--img-ocr", action="store_true")
    ap.add_argument("--compact", action="store_true", help="丢掉无文字/描述的纯布局节点，减少喂给模型的 token")
    ap.add_argument("--max-items", type=int, default=MAX_ITEMS)
    ap.add_argument("--brief", action="store_true", help="节点输出为 [id,cls,text,cx,cy,C] 数组，省约 60%% token")
    ap.add_argument("--display", type=str, default=None, help="虚拟屏 displayId，或 vd 表示自动创建/复用 HermesVD 虚拟屏")
    ap.add_argument("--serial", type=str, default=None)
    args = ap.parse_args()
    display = None
    if args.display not in (None, "", "0"):
        try:
            display = ensure_virtual_display(args.serial) if args.display == "vd" else int(args.display)
        except Exception as exc:
            print(json.dumps({"status": "ERROR", "error": str(exc)}, ensure_ascii=False)); sys.exit(1)

    def dark_on():
        """暗屏模式：亮度压到最低 + 持亮屏唤醒锁。系统不休眠、不锁屏，截图/控件树/点击照常。"""
        target = resolve_serial(args.serial)
        cur = adb_bytes(["shell", "cmd display get-brightness"], timeout=8, serial=target).decode(errors="ignore").strip()
        adb_bytes(["push", VD_JAR, "/data/local/tmp/vd.jar"], timeout=20, serial=target)
        kill_matching("VDisplay power", target)
        adb_bytes(["shell", "setsid nohup sh -c 'CLASSPATH=/data/local/tmp/vd.jar LD_LIBRARY_PATH=/system/lib64 exec app_process /system/bin VDisplay power off' > /data/local/tmp/vd_power.log 2>&1 </dev/null &"], timeout=8, serial=target)
        time.sleep(1.5)
        log = adb_bytes(["shell", "cat /data/local/tmp/vd_power.log"], timeout=5, serial=target).decode(errors="ignore").strip()
        adb_bytes(["shell", "echo '%s' > /data/local/tmp/hermes_dark_brightness" % cur], timeout=5, serial=target)
        adb_bytes(["shell", "cmd display set-brightness 0"], timeout=8, serial=target)
        return {"wakelock_log": log, "brightness_before": cur}

    def dark_off():
        target = resolve_serial(args.serial)
        kill_matching("VDisplay power", target)
        prev = ""
        try:
            prev = adb_bytes(["shell", "cat /data/local/tmp/hermes_dark_brightness"], timeout=5, serial=target).decode(errors="ignore").strip()
        except Exception:
            pass
        if prev:
            adb_bytes(["shell", "cmd display set-brightness " + prev], timeout=8, serial=target)
        return {"brightness_restored": prev}

    try:
        if args.action == "inspect":
            print(json.dumps(dump_screen(args.img_ocr, display, args.serial, args.compact, args.max_items, args.brief), ensure_ascii=False))
        elif args.action == "tap":
            human_tap(args.x, args.y, display, args.serial)
            print(json.dumps({"ok": True, "tapped": [args.x, args.y], "display": display or 0}))
        elif args.action == "swipe":
            cmd = ["shell", "input"] + (["-d", str(display)] if display is not None else [])
            cmd += ["swipe", str(args.x), str(args.y), str(args.x2), str(args.y2), str(args.dur)]
            adb_bytes(cmd, serial=args.serial); print(json.dumps({"ok": True}))
        elif args.action == "paste":
            input_chinese(args.text, display, args.serial); print(json.dumps({"ok": True}))
        elif args.action == "key":
            cmd = ["shell", "input"] + (["-d", str(display)] if display is not None else []) + ["keyevent", args.keycode]
            adb_bytes(cmd, serial=args.serial); print(json.dumps({"ok": True}))
        elif args.action == "intent":
            cmd = ["shell", "am", "start"] + (["--display", str(display)] if display is not None else []) + ["-a", "android.intent.action.VIEW", "-d", args.uri]
            adb_bytes(cmd, serial=args.serial)
            print(json.dumps({"ok": True, "uri": args.uri, "display": display or 0}))
        elif args.action == "clipboard":
            out = subprocess.check_output(["termux-clipboard-get"], timeout=6).decode("utf-8", errors="ignore")
            print(json.dumps({"clipboard": out}, ensure_ascii=False))
        elif args.action == "vd":
            print(json.dumps({"ok": True, "display_id": ensure_virtual_display(args.serial)}))
        elif args.action == "vd-off":
            target = resolve_serial(args.serial)
            print(json.dumps({"ok": True, "killed": kill_matching("VDisplay create", target)}))
        elif args.action == "dark":
            print(json.dumps({"ok": True, "log": dark_on()}))
        elif args.action == "undark":
            print(json.dumps({"ok": True, "log": dark_off()}))
        elif args.action == "unlock":
            print(json.dumps(unlock_device(args.serial), ensure_ascii=False))
        elif args.action == "lock":
            adb_bytes(["shell", "input keyevent KEYCODE_SLEEP"], timeout=5, serial=args.serial)
            print(json.dumps({"ok": True, "screen": "off+locked"}))
        elif args.action == "keyguard":
            out = adb_bytes(["shell", "dumpsys power"], timeout=8, serial=args.serial).decode(errors="ignore")
            m = re.search(r"mWakefulness=(\w+)", out)
            print(json.dumps({"keyguard": keyguard_showing(args.serial), "wakefulness": m.group(1) if m else "?", "pin_configured": bool(read_pin())}))
    except Exception as exc:
        print(json.dumps({"status": "ERROR", "error": str(exc)}, ensure_ascii=False))
        sys.exit(1)
