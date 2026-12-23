/*
 * ferrum-runner LIBRARY runs one xray client config on Ferrum, the core inside
 * the Incy app. Ferrum ships only as a shared library that allows one instance
 * per process and aborts the process on some failures, so the exporter runs it
 * here instead of loading it.
 *
 * stdin:  the config's length in bytes, a newline, then the config. The config
 *         is a credential, so it never goes on the command line. The instance
 *         stops when stdin closes, which also covers a killed exporter.
 * fd 3:   "version <v>", then "ok" or "error <message>", one per line. Ferrum
 *         writes its own log to stdout, so the replies need their own channel.
 */
#include <dlfcn.h>
#include <stdio.h>
#include <stdlib.h>
#include <unistd.h>

#define REPLY_FD 3
#define MAX_CONFIG (8UL << 20)

typedef const char *(*version_fn)(void);
typedef void *(*start_fn)(const char *config, size_t len, char **err);
typedef void (*stop_fn)(void *instance);

static void reply(const char *kind, const char *text) {
    dprintf(REPLY_FD, "%s ", kind);
    for (; *text; text++) dprintf(REPLY_FD, "%c", *text == '\n' ? ' ' : *text);
    dprintf(REPLY_FD, "\n");
}

static int read_full(char *buf, size_t len) {
    while (len > 0) {
        ssize_t n = read(STDIN_FILENO, buf, len);
        if (n <= 0) return -1;
        buf += n;
        len -= (size_t)n;
    }
    return 0;
}

/* Reads byte by byte: buffering would swallow the start of the config. */
static size_t read_length(void) {
    size_t len = 0;
    char c;
    while (read_full(&c, 1) == 0) {
        if (c == '\n') return len;
        if (c < '0' || c > '9') return 0;
        len = len * 10 + (size_t)(c - '0');
        if (len > MAX_CONFIG) return 0;
    }
    return 0;
}

int main(int argc, char **argv) {
    if (argc != 2) {
        fprintf(stderr, "usage: ferrum-runner LIBRARY\n");
        return 2;
    }

    void *lib = dlopen(argv[1], RTLD_NOW | RTLD_LOCAL);
    if (!lib) {
        fprintf(stderr, "%s\n", dlerror());
        return 2;
    }
    version_fn version = (version_fn)dlsym(lib, "xray_version");
    start_fn start = (start_fn)dlsym(lib, "xray_start");
    stop_fn stop = (stop_fn)dlsym(lib, "xray_stop");
    if (!version || !start || !stop) {
        fprintf(stderr, "%s has no xray_version, xray_start or xray_stop\n", argv[1]);
        return 2;
    }
    reply("version", version());

    size_t len = read_length();
    char *config = len ? malloc(len + 1) : NULL;
    if (!config || read_full(config, len) != 0) {
        fprintf(stderr, "no config on stdin\n");
        return 2;
    }
    config[len] = '\0';

    char *err = NULL;
    void *instance = start(config, len, &err);
    if (!instance) {
        reply("error", err ? err : "no reason given");
        return 1;
    }
    dprintf(REPLY_FD, "ok\n");

    char buf[64];
    while (read(STDIN_FILENO, buf, sizeof buf) > 0) {
    }
    stop(instance);
    return 0;
}
