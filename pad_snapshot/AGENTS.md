# Xiaomi Pad 9 Pro Max (玄戒 O3 / yingtian) 本机自进化 Agent 规范

## 设备基线参数
- 机型：Xiaomi Pad 9 Pro Max (`M367FC` / `yingtian`)，16GB RAM + 512GB，玄戒 O3 (10 核 Arm C1 SME2)
- 系统：澎湃 OS 4 (`OS4.0.21.0.XBMCNXM`, Android 17, Linux 6.18.21)
- 屏幕参数：Physical size: 2272x3408 | Physical density: 400
- 控屏技能：`~/.hermes/skills/pad-control/`（核心脚本 `scripts/pad_ctl.py`）
- 原生 Python 解释器（含 RapidOCR / ONNX Runtime / OpenCV）：`/data/data/com.termux/files/usr/bin/python3`

## 五条控屏与自编程铁律
1. **微信禁用 `clickable==true` 盲筛**：微信节点 `clickable` 属性常失真为 `false`，只要含 `text` / `content-desc` 或位于会话气泡区的 `ImageView` / `View` 一律保留坐标。
2. **内存流极速读树 + Hash 判重**：优先走 `uiautomator dump --compressed /dev/tty` 内存流并比对 `screen_hash`，仅当空树/毒树（如小程序、H5、Canvas）时自动降级 `RapidOCR`。
3. **图片按 `Bounds` 局部裁切识图**：需要读聊天图片文字时使用 `inspect --img-ocr`，按节点矩形框内存裁切后送入玄戒 O3 本机 `RapidOCR`。
4. **防风控物理坐标与剪贴板中文输入**：敏感 App 一律走带随机像素抖动与随机按压时长的物理点击（`tap`），中文输入走 `termux-clipboard-set` + `KEYCODE_PASTE (279)`，高频页面优先发 `Intent / DeepLink` 直达。
5. **`FLAG_SECURE` 黑屏安全熔断**：截屏均值过低触发 `HUMAN_REQUIRED` 时立即挂起任务通知人工输入密码/支付确认，严禁盲点重试。
