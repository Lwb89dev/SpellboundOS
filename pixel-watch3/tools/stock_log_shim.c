/* LD_PRELOAD shim that routes stock liblog output to stderr when logd is absent. */
#include <stdarg.h>
#include <stdio.h>

int __android_log_vprint(int priority, const char *tag, const char *format, va_list args)
{
    if (priority < 4)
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
