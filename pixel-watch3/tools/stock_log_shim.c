/* LD_PRELOAD shim that routes stock liblog output to stderr and supplies
 * required stock vendor properties when Android property_service/logd are absent. */
#include <inttypes.h>
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static int min_log_priority(void)
{
    static int cached = -1;
    if (cached < 0) {
        const char *env = getenv("SPELLBOUND_LOG_MIN_PRIO");
        int v = env ? atoi(env) : 4;
        cached = (v >= 1 && v <= 7) ? v : 4;
    }
    return cached;
}

static const char *lookup_stock_prop(const char *key)
{
    if (!key)
        return NULL;
    /* Stock /vendor/build.prop requires uncached DMA heap for ADSP OOB GPR shared memory. */
    if (strcmp(key, "vendor.audio.gsl.shmem.dmaheap.uncached") == 0)
        return "true";
    if (min_log_priority() <= 3 &&
        (strcmp(key, "vendor.audio.args.enable.debug.logs") == 0 ||
         strcmp(key, "vendor.audio.gpr.enable.packet.logs") == 0))
        return "true";
    return NULL;
}

int property_get(const char *key, char *value, const char *default_value)
{
    const char *v = lookup_stock_prop(key);
    if (!v)
        v = default_value ? default_value : "";
    size_t n = strlen(v);
    if (n > 91)
        n = 91;
    if (value) {
        memcpy(value, v, n);
        value[n] = '\0';
    }
    return (int)n;
}

int8_t property_get_bool(const char *key, int8_t default_value)
{
    const char *v = lookup_stock_prop(key);
    if (!v)
        return default_value;
    if (strcmp(v, "1") == 0 || strcmp(v, "true") == 0 || strcmp(v, "y") == 0 || strcmp(v, "yes") == 0)
        return 1;
    if (strcmp(v, "0") == 0 || strcmp(v, "false") == 0 || strcmp(v, "n") == 0 || strcmp(v, "no") == 0)
        return 0;
    return default_value;
}

int __android_log_vprint(int priority, const char *tag, const char *format, va_list args)
{
    if (priority < min_log_priority())
        return 0;
    fprintf(stderr, "%s: ", tag ? tag : "Android");
    int result = vfprintf(stderr, format, args);
    fputc('\n', stderr);
    return result;
}

int __android_log_print(int priority, const char *tag, const char *format, ...)
{
    va_list args;
    va_start(args, format);
    int result = __android_log_vprint(priority, tag, format, args);
    va_end(args);
    return result;
}

int __android_log_write(int priority, const char *tag, const char *message)
{
    return __android_log_print(priority, tag, "%s", message);
}

int __android_log_buf_write(int buffer, int priority, const char *tag, const char *message)
{
    (void)buffer;
    return __android_log_write(priority, tag, message);
}

int __android_log_buf_print(int buffer, int priority, const char *tag, const char *format, ...)
{
    (void)buffer;
    va_list args;
    va_start(args, format);
    int result = __android_log_vprint(priority, tag, format, args);
    va_end(args);
    return result;
}
