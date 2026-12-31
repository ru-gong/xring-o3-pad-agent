// kb_proxy.c — 小米平板实体键盘 "Mac 键位代理"（以 adb shell 身份运行，无需 root）
//
// 作用：独占抓取物理键盘（EVIOCGRAB），用 uinput 建一把同名虚拟键盘，把所有按键事件原样转发，
//       仅在“交换模式”下把 左/右 Alt ↔ 左/右 Meta(Win) 对调。配合 UU 远程默认映射
//       （Win→⌘ Command，Alt→⌥ Option），平板键盘上紧挨空格的 Alt 就变成 Mac 的 ⌘，
//       Win 变成 ⌥，位置与 Mac 原生键盘一致。不交换时虚拟键盘与物理键盘完全等价。
//
// 模式（--mode）：
//   auto : 仅当指定包名（默认 com.netease.uuremote）在前台时交换；其余时间直通（默认）
//   on   : 永远交换
//   off  : 永远直通（仅用于调试）
//
// 安全性：进程退出/崩溃时 EVIOCGRAB 自动释放，物理键盘立即恢复原样；uinput 设备随进程销毁。
//         键盘被拆下/重连时会自动重新查找并抓取。
// 限制：HyperOS 的 shell 域对 /dev/input 只有读权限，LED 输出（CapsLock 灯）无法回写给物理键盘。
//
// 编译（Termux）：clang -O2 -o kb_proxy kb_proxy.c
// 运行：adb shell "setsid nohup /data/local/tmp/kb_proxy >/dev/null 2>&1 </dev/null &"
#define _GNU_SOURCE
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <errno.h>
#include <fcntl.h>
#include <unistd.h>
#include <dirent.h>
#include <time.h>
#include <sys/select.h>
#include <sys/ioctl.h>
#include <sys/stat.h>
#include <sys/inotify.h>
#include <linux/input.h>
#include <linux/uinput.h>

#ifndef BITS_PER_LONG
#define BITS_PER_LONG 64
#endif
#define NBITS(x) ((((x) / 8) + 8) & ~(size_t)7)   // 字节数，必须是 sizeof(long) 的整数倍，否则 EVIOCGBIT 返回 EINVAL
#ifndef UI_SET_PHYSNAME
#define UI_SET_PHYSNAME _IOW(UINPUT_IOCTL_BASE, 108, char*)
#endif
#ifndef test_bit
#define test_bit(arr, bit) (!!((arr)[(bit) / 8] & (1u << ((bit) % 8))))
#endif
#define CHECK_MS 2500          // auto 模式下检查前台的间隔（毫秒）
#define LOG_PATH "/data/local/tmp/kb_proxy.log"

static FILE *g_log;
#define LOGI(...) do { if (g_log) { time_t t = time(NULL); struct tm tm; localtime_r(&t, &tm); \
    fprintf(g_log, "%02d:%02d:%02d ", tm.tm_hour, tm.tm_min, tm.tm_sec); fprintf(g_log, __VA_ARGS__); fputc('\n', g_log); fflush(g_log); } } while (0)

// 在 /dev/input 里按名字找物理节点；同名多个时取编号最小的（物理节点），跳过 uinput 自己造出来的
static int find_device_by_name(const char *want, char *path_out, size_t n) {
    DIR *d = opendir("/dev/input");
    if (!d) return -1;
    struct dirent *e;
    char best[PATH_MAX] = "";
    while ((e = readdir(d))) {
        if (strncmp(e->d_name, "event", 5) != 0) continue;
        char p[PATH_MAX];
        snprintf(p, sizeof p, "/dev/input/%s", e->d_name);
        int fd = open(p, O_RDONLY | O_CLOEXEC);
        if (fd < 0) continue;
        char name[256] = "";
        ioctl(fd, EVIOCGNAME(sizeof name - 1), name);
        close(fd);
        if (strcmp(name, want) == 0 && (!best[0] || strcmp(p, best) < 0))
            snprintf(best, sizeof best, "%s", p);
    }
    closedir(d);
    if (!best[0]) return -1;
    snprintf(path_out, n, "%s", best);
    return 0;
}

static int remap_key(int code) {
    switch (code) {
        case KEY_LEFTALT:   return KEY_LEFTMETA;
        case KEY_LEFTMETA:  return KEY_LEFTALT;
        case KEY_RIGHTALT:  return KEY_RIGHTMETA;
        case KEY_RIGHTMETA: return KEY_RIGHTALT;
        default: return code;
    }
}

// 前台包名是否匹配 want。返回 1/0，查询失败返回 -1。只在启动时和每 30s 兜底调用（平时靠 logcat 事件驱动）
static int foreground_matches(const char *want) {
    // 息屏时没有 topResumedActivity 行，退而取 ResumedActivity 行
    FILE *fp = popen("dumpsys activity activities 2>/dev/null | grep -m1 -E 'topResumedActivity|^ *ResumedActivity:'", "r");
    if (!fp) return -1;
    char line[1024];
    int found = 0, ok = 0;
    if (fgets(line, sizeof line, fp)) {
        found = 1;
        // 行形如: topResumedActivity=ActivityRecord{123 u0 com.pkg/.Activity t12}
        char *p = strstr(line, " u0 ");
        if (p) {
            p += 4;
            ok = (strncmp(p, want, strlen(want)) == 0 && (p[strlen(want)] == '/' || p[strlen(want)] == ' '));
        }
    }
    pclose(fp);
    return found ? ok : -1;
}

// 从 logcat -v raw -s wm_set_resumed_activity 的一行里取包名是否匹配：
// 行形如: [0,com.miui.home/.launcher.Launcher,resumeTopActivity - onActivityStateChanged]
static int parse_resumed_line(const char *line, const char *want) {
    const char *p = strchr(line, ',');            // 跳过 [0,
    if (!p) return -1;
    p++;
    size_t n = strlen(want);
    if (strncmp(p, want, n) != 0) return 0;
    return (p[n] == '/' || p[n] == ',' || p[n] == ']');
}

// 事件驱动：订阅 system_server 的 wm_set_resumed_activity，前台一变立刻切换，无需轮询
static FILE *open_resume_log(void) {
    // -T 1：只回放最近 1 条（作为初始状态参考），避免启动时回放整个环形缓冲区导致 ON/OFF 抖动
    return popen("logcat -b events -v raw -T 1 -s wm_set_resumed_activity", "r");
}

// 通过虚拟键盘把字符串打出去：支持 0-9 a-z 以及 '\n'(回车)。用于锁屏输 PIN，PIN 不经命令行
static int key_code_for(char c) {
    if (c >= '1' && c <= '9') return KEY_1 + (c - '1');   // KEY_1=2 .. KEY_9=10
    if (c == '0') return KEY_0;                            // KEY_0=11
    if (c >= 'a' && c <= 'z') return KEY_A + (c - 'a');
    if (c >= 'A' && c <= 'Z') return KEY_A + (c - 'A');    // 不处理 shift，仅小写位
    if (c == '\n' || c == '\r') return KEY_ENTER;
    if (c == ' ') return KEY_SPACE;
    return -1;
}
static void type_string(int ufd, const char *s) {
    struct input_event ev;
    for (; *s; s++) {
        int code = key_code_for(*s);
        if (code < 0) continue;
        memset(&ev, 0, sizeof ev); ev.type = EV_KEY; ev.code = code; ev.value = 1; write(ufd, &ev, sizeof ev);
        memset(&ev, 0, sizeof ev); ev.type = EV_SYN; ev.code = SYN_REPORT; ev.value = 0; write(ufd, &ev, sizeof ev);
        usleep(40000);
        memset(&ev, 0, sizeof ev); ev.type = EV_KEY; ev.code = code; ev.value = 0; write(ufd, &ev, sizeof ev);
        memset(&ev, 0, sizeof ev); ev.type = EV_SYN; ev.code = SYN_REPORT; ev.value = 0; write(ufd, &ev, sizeof ev);
        usleep(40000);
    }
}

// 抓取物理键盘并转发，直到设备消失或出错。返回后调用方决定是否重来
static int run_once(const char *dev_name, int mode_auto, int mode_on, const char *match_pkg) {
    char path[PATH_MAX];
    if (find_device_by_name(dev_name, path, sizeof path) != 0) return 1;

    // HyperOS 的 shell 域对 input_device 只有读权限（sendevent 报 Permission denied），
    // 所以用 O_RDONLY 打开；EVIOCGRAB 不要求写权限。
    int pfd = open(path, O_RDONLY | O_NONBLOCK | O_CLOEXEC);
    if (pfd < 0) { LOGI("open %s failed: %s", path, strerror(errno)); return 1; }
    if (ioctl(pfd, EVIOCGRAB, 1) < 0) {
        LOGI("EVIOCGRAB %s failed: %s", path, strerror(errno));
        close(pfd); return 2;
    }
    LOGI("grabbed %s", path);

    unsigned char bits[NBITS(KEY_MAX)] = {0};
    unsigned char types[NBITS(EV_MAX)] = {0};
    unsigned char leds[NBITS(LED_MAX)] = {0};
    unsigned char mscs[NBITS(MSC_MAX)] = {0};
    char name[256] = "kb_proxy", phys[256] = "";
    struct input_id id = { .bustype = BUS_USB, .vendor = 1, .product = 1, .version = 1 };
    ioctl(pfd, EVIOCGNAME(sizeof name - 1), name);
    ioctl(pfd, EVIOCGPHYS(sizeof phys - 1), phys);
    ioctl(pfd, EVIOCGID, &id);
    if (ioctl(pfd, EVIOCGBIT(0, EV_MAX), types) < 0) LOGI("EVIOCGBIT types failed: %s", strerror(errno));
    if (ioctl(pfd, EVIOCGBIT(EV_KEY, KEY_MAX), bits) < 0) LOGI("EVIOCGBIT keys failed: %s", strerror(errno));
    if (ioctl(pfd, EVIOCGBIT(EV_LED, LED_MAX), leds) < 0) LOGI("EVIOCGBIT leds failed: %s", strerror(errno));
    if (ioctl(pfd, EVIOCGBIT(EV_MSC, MSC_MAX), mscs) < 0) LOGI("EVIOCGBIT msc failed: %s", strerror(errno));
    { int nk = 0; for (int k = 0; k <= KEY_MAX; k++) if (test_bit(bits, k)) nk++;
      LOGI("phys caps: types=%02x%02x keys=%d leds=%02x", types[1], types[0], nk, leds[0]); }

    int ufd = open("/dev/uinput", O_RDWR | O_NONBLOCK | O_CLOEXEC);
    if (ufd < 0) { LOGI("open /dev/uinput failed: %s", strerror(errno)); ioctl(pfd, EVIOCGRAB, 0); close(pfd); return 3; }

    if (test_bit(types, EV_SYN)) ioctl(ufd, UI_SET_EVBIT, EV_SYN);
    if (test_bit(types, EV_KEY)) ioctl(ufd, UI_SET_EVBIT, EV_KEY);
    if (test_bit(types, EV_LED)) ioctl(ufd, UI_SET_EVBIT, EV_LED);
    if (test_bit(types, EV_MSC)) ioctl(ufd, UI_SET_EVBIT, EV_MSC);
    if (test_bit(types, EV_REP)) ioctl(ufd, UI_SET_EVBIT, EV_REP);
    if (test_bit(types, EV_SND)) ioctl(ufd, UI_SET_EVBIT, EV_SND);
    for (int k = 0; k <= KEY_MAX; k++) if (test_bit(bits, k)) ioctl(ufd, UI_SET_KEYBIT, k);
    for (int k = 0; k <= LED_MAX; k++) if (test_bit(leds, k)) ioctl(ufd, UI_SET_LEDBIT, k);
    for (int k = 0; k <= MSC_MAX; k++) if (test_bit(mscs, k)) ioctl(ufd, UI_SET_MSCBIT, k);

    struct uinput_setup usetup;
    memset(&usetup, 0, sizeof usetup);
    snprintf(usetup.name, sizeof usetup.name, "%s", name);
    usetup.id = id;
    if (ioctl(ufd, UI_DEV_SETUP, &usetup) < 0) { LOGI("UI_DEV_SETUP failed: %s", strerror(errno)); ioctl(pfd, EVIOCGRAB, 0); close(pfd); close(ufd); return 4; }
    if (phys[0]) ioctl(ufd, UI_SET_PHYSNAME, phys);
    if (ioctl(ufd, UI_DEV_CREATE) < 0) { LOGI("UI_DEV_CREATE failed: %s", strerror(errno)); ioctl(pfd, EVIOCGRAB, 0); close(pfd); close(ufd); return 5; }
    LOGI("virtual keyboard created (\"%s\")", name);

    int swap = mode_on;
    int rc = 0;
    FILE *lg = NULL;            // logcat 管道：前台切换事件
    int lfd = -1;
    if (mode_auto) {
        int m = foreground_matches(match_pkg);
        swap = (m == 1);
        LOGI("initial swap=%s (fg check=%d)", swap ? "ON" : "OFF", m);
        lg = open_resume_log();
        if (lg) lfd = fileno(lg);
    }
    struct timespec last_check; clock_gettime(CLOCK_MONOTONIC, &last_check);
    // inotify 监听 /data/local/tmp：出现 kb_type 文件就把它内容当按键序列从虚拟键盘打出去
    // （用于在锁屏输 PIN：PIN 经 stdin 写入文件，不出现在任何命令行/logcat 里）
    int ifd = inotify_init1(IN_NONBLOCK | IN_CLOEXEC);
    if (ifd >= 0) inotify_add_watch(ifd, "/data/local/tmp", IN_CLOSE_WRITE | IN_MOVED_TO);
    for (;;) {
        fd_set rfds; FD_ZERO(&rfds); FD_SET(pfd, &rfds); FD_SET(ufd, &rfds);
        int maxfd = (pfd > ufd ? pfd : ufd) + 1;
        if (lfd >= 0) { FD_SET(lfd, &rfds); if (lfd >= maxfd) maxfd = lfd + 1; }
        if (ifd >= 0) { FD_SET(ifd, &rfds); if (ifd >= maxfd) maxfd = ifd + 1; }
        struct timeval tv = { .tv_sec = (ifd >= 0 ? 30 : 1), .tv_usec = 0 };   // 30s 兜底复查一次前台（无 inotify 时 1s 轮询）
        int r = select(maxfd, &rfds, NULL, NULL, &tv);
        if (r < 0) { if (errno == EINTR) continue; LOGI("select: %s", strerror(errno)); rc = 1; break; }

        if (ifd >= 0 && FD_ISSET(ifd, &rfds)) {
            char buf[4096];
            while (read(ifd, buf, sizeof buf) > 0) {}   // 事件内容不重要，只当触发器
        }
        {
            const char *tf = "/data/local/tmp/kb_type";
            if (access(tf, R_OK) == 0) {
                char content[256] = ""; FILE *f = fopen(tf, "r");
                if (f) { if (!fgets(content, sizeof content, f)) content[0] = 0; fclose(f); unlink(tf); }
                size_t cl = strlen(content);
                while (cl && (content[cl-1] == '\n' || content[cl-1] == '\r')) content[--cl] = 0;
                if (cl) { type_string(ufd, content); LOGI("typed %zu chars from kb_type", cl); }
            }
        }

        if (mode_auto) {
            if (lfd >= 0 && FD_ISSET(lfd, &rfds)) {
                // 用 read() 自己分行，避免 stdio fgets 在管道暂时无数据时阻塞
                static char lbuf[4096]; static size_t llen = 0;
                ssize_t n = read(lfd, lbuf + llen, sizeof lbuf - 1 - llen);
                if (n <= 0) { lbuf[llen] = 0; }
                else {
                    llen += (size_t)n; lbuf[llen] = 0;
                    char *start = lbuf, *nl;
                    while ((nl = strchr(start, '\n')) != NULL) {
                        *nl = 0;
                        int m = parse_resumed_line(start, match_pkg);
                        if (m >= 0) {
                            int ns = (m == 1);
                            if (ns != swap) { swap = ns; LOGI("swap -> %s (resume event)", swap ? "ON (target app foreground)" : "OFF"); }
                        }
                        start = nl + 1;
                    }
                    llen = strlen(start);
                    if (llen < sizeof lbuf) memmove(lbuf, start, llen); else llen = 0;
                }
                if (n == 0 || (n < 0 && errno != EAGAIN && errno != EWOULDBLOCK && errno != EINTR)) {   // logcat 管道断了，2s 后重开
                    pclose(lg); lg = NULL; lfd = -1;
                    LOGI("logcat pipe ended, reopening in 2s");
                    sleep(2);
                    lg = open_resume_log(); if (lg) lfd = fileno(lg);
                    int m = foreground_matches(match_pkg);
                    int ns = (m == 1);
                    if (ns != swap) { swap = ns; LOGI("swap -> %s (after reopen)", swap ? "ON" : "OFF"); }
                }
            }
            struct timespec now; clock_gettime(CLOCK_MONOTONIC, &now);
            if (now.tv_sec - last_check.tv_sec >= 30) {
                last_check = now;
                int m = foreground_matches(match_pkg);
                int ns = (m == 1);
                if (ns != swap) { swap = ns; LOGI("swap -> %s (30s fallback)", swap ? "ON (target app foreground)" : "OFF"); }
            }
        }

        if (FD_ISSET(pfd, &rfds)) {
            struct input_event ev; ssize_t n; int bad = 0;
            while ((n = read(pfd, &ev, sizeof ev)) > 0) {
                if ((size_t)n < sizeof ev) { bad = 1; break; }
                if (swap && ev.type == EV_KEY) ev.code = remap_key(ev.code);
                if (write(ufd, &ev, sizeof ev) < 0) { LOGI("write uinput: %s", strerror(errno)); bad = 1; break; }
            }
            if (bad) { rc = 1; break; }
            if (n <= 0 && errno != EAGAIN && errno != EWOULDBLOCK) { LOGI("physical device gone: %s", strerror(errno)); rc = 1; break; }
        }
        if (FD_ISSET(ufd, &rfds)) {
            struct input_event ev; ssize_t n;
            while ((n = read(ufd, &ev, sizeof ev)) > 0) {
                if ((size_t)n < sizeof ev) break;
                // LED/SND 等输出事件尝试回写给物理键盘（本机 shell 无写权限，会静默失败）
                if (write(pfd, &ev, sizeof ev) < 0) { /* ignore */ }
            }
        }
    }
    if (lg) pclose(lg);
    ioctl(ufd, UI_DEV_DESTROY);
    close(ufd);
    ioctl(pfd, EVIOCGRAB, 0);
    close(pfd);
    LOGI("released (rc=%d)", rc);
    return rc;
}

int main(int argc, char **argv) {
    const char *dev_name = "Xiaomi Keyboard";
    const char *mode = "auto";
    const char *match_pkg = "com.netease.uuremote";
    for (int i = 1; i < argc; i++) {
        if (!strcmp(argv[i], "--name") && i + 1 < argc) dev_name = argv[++i];
        else if (!strcmp(argv[i], "--mode") && i + 1 < argc) mode = argv[++i];
        else if (!strcmp(argv[i], "--match-pkg") && i + 1 < argc) match_pkg = argv[++i];
    }
    int mode_auto = !strcmp(mode, "auto"), mode_on = !strcmp(mode, "on");

    g_log = fopen(LOG_PATH, "a");
    LOGI("start mode=%s pkg=%s dev=\"%s\"", mode, match_pkg, dev_name);

    // 键盘拆下/重连、uinput 异常都回到这里重来
    for (;;) {
        int rc = run_once(dev_name, mode_auto, mode_on, match_pkg);
        if (rc == 3) { LOGI("uinput 不可用，退出"); return 3; }   // 环境问题，重试无意义
        if (rc == 2) { LOGI("设备已被别的进程抓取（已有 kb_proxy 在跑？），退出"); return 2; }
        LOGI("retry in 2s (rc=%d)", rc);
        sleep(2);
    }
}
