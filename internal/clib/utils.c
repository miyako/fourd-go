/*
 * Small portability and buffer helpers for lib4d_sql.
 */
#include "fourd_int.h"

#if defined(_WIN32)
#  include <windows.h>
#else
#  include <time.h>
#endif

/* ------------------------------------------------------------------ */
/* Buffer                                                             */
/* ------------------------------------------------------------------ */
void fourd_buf_init(FOURD_BUF *buf)
{
    buf->data = NULL;
    buf->len = 0;
    buf->cap = 0;
}

void fourd_buf_free(FOURD_BUF *buf)
{
    if (buf == NULL)
        return;
    free(buf->data);
    fourd_buf_init(buf);
}

void fourd_buf_reset(FOURD_BUF *buf)
{
    if (buf == NULL)
        return;
    buf->len = 0;
    if (buf->data != NULL)
        buf->data[0] = '\0';
}

static int fourd_buf_reserve(FOURD_BUF *buf, size_t extra)
{
    size_t needed;
    size_t cap;
    char *p;

    if (buf == NULL)
        return 1;
    if (extra > (size_t)-1 - buf->len - 1)
        return 1;
    needed = buf->len + extra + 1;
    if (needed <= buf->cap)
        return 0;

    cap = buf->cap == 0 ? 256 : buf->cap;
    while (cap < needed) {
        if (cap > ((size_t)-1) / 2)
            return 1;
        cap *= 2;
    }
    p = (char *)realloc(buf->data, cap);
    if (p == NULL)
        return 1;
    buf->data = p;
    buf->cap = cap;
    return 0;
}

int fourd_buf_append(FOURD_BUF *buf, const void *data, size_t len)
{
    if (len == 0)
        return 0;
    if (data == NULL)
        return 1;
    if (fourd_buf_reserve(buf, len) != 0)
        return 1;
    memcpy(buf->data + buf->len, data, len);
    buf->len += len;
    buf->data[buf->len] = '\0';
    return 0;
}

int fourd_buf_append_str(FOURD_BUF *buf, const char *text)
{
    return text == NULL ? 0 : fourd_buf_append(buf, text, strlen(text));
}

int fourd_buf_append_char(FOURD_BUF *buf, char c)
{
    return fourd_buf_append(buf, &c, 1);
}

int fourd_buf_appendf(FOURD_BUF *buf, const char *format, ...)
{
    char stack[512];
    va_list ap;
    int needed;

    va_start(ap, format);
    needed = vsnprintf(stack, sizeof(stack), format, ap);
    va_end(ap);
    if (needed < 0)
        return 1;
    if ((size_t)needed < sizeof(stack))
        return fourd_buf_append(buf, stack, (size_t)needed);

    {
        char *heap;
        int result;

        if (needed > 64 * 1024 * 1024)
            return 1;
        heap = (char *)malloc((size_t)needed + 1);
        if (heap == NULL)
            return 1;
        va_start(ap, format);
        vsnprintf(heap, (size_t)needed + 1, format, ap);
        va_end(ap);
        result = fourd_buf_append(buf, heap, (size_t)needed);
        free(heap);
        return result;
    }
}

char *fourd_buf_detach_string(FOURD_BUF *buf)
{
    char *result;

    if (buf == NULL)
        return NULL;
    if (buf->data == NULL) {
        result = (char *)calloc(1, 1);
        return result;
    }
    result = buf->data;
    fourd_buf_init(buf);
    return result;
}

/* ------------------------------------------------------------------ */
/* Errors                                                             */
/* ------------------------------------------------------------------ */
void fourd_set_error(FOURD *cnx, FOURD_LONG8 code, const char *message)
{
    if (cnx == NULL)
        return;
    cnx->error_code = code;
    cnx->status = code == 0 ? FOURD_OK : FOURD_ERROR;
    if (message == NULL)
        message = "";
    snprintf(cnx->error_string, sizeof(cnx->error_string), "%s", message);
}

void fourd_set_errorf(FOURD *cnx, FOURD_LONG8 code, const char *format, ...)
{
    char stack[512];
    va_list ap;

    if (cnx == NULL)
        return;
    va_start(ap, format);
    vsnprintf(stack, sizeof(stack), format, ap);
    va_end(ap);
    fourd_set_error(cnx, code, stack);
}

void fourd_result_set_error(FOURD_RESULT *res, FOURD_LONG8 code,
                            const char *message)
{
    if (res == NULL)
        return;
    res->status = code == 0 ? FOURD_OK : FOURD_ERROR;
    res->error_code = code;
    if (message == NULL)
        message = "";
    snprintf(res->error_string, sizeof(res->error_string), "%s", message);
}

void fourd_result_set_errorf(FOURD_RESULT *res, FOURD_LONG8 code,
                             const char *format, ...)
{
    char stack[512];
    va_list ap;

    if (res == NULL)
        return;
    va_start(ap, format);
    vsnprintf(stack, sizeof(stack), format, ap);
    va_end(ap);
    fourd_result_set_error(res, code, stack);
}

/* ------------------------------------------------------------------ */
/* Strings                                                            */
/* ------------------------------------------------------------------ */
int fourd_ascii_casecmp(const char *a, const char *b)
{
    unsigned char ca;
    unsigned char cb;

    if (a == b)
        return 0;
    if (a == NULL)
        return -1;
    if (b == NULL)
        return 1;
    for (;; a++, b++) {
        ca = (unsigned char)*a;
        cb = (unsigned char)*b;
        if (ca >= 'A' && ca <= 'Z')
            ca = (unsigned char)(ca - 'A' + 'a');
        if (cb >= 'A' && cb <= 'Z')
            cb = (unsigned char)(cb - 'A' + 'a');
        if (ca != cb)
            return (int)ca - (int)cb;
        if (ca == '\0')
            return 0;
    }
}

/*
 * Convert UTF-16LE code units (the 4D SQL wire representation) to UTF-8.
 * Invalid surrogate sequences are replaced by U+FFFD.
 */
int fourd_utf16le_to_utf8(const unsigned char *src, size_t units, char **out,
                          int *out_len)
{
    char *dst;
    size_t i;
    size_t n = 0;

    if (out == NULL)
        return 1;
    if (out_len != NULL)
        *out_len = 0;
    *out = NULL;
    if (src == NULL && units != 0)
        return 1;
    dst = (char *)malloc(units * 3 + 1);
    if (dst == NULL)
        return 1;

    for (i = 0; i < units; i++) {
        uint32_t cp = (uint32_t)src[i * 2] | ((uint32_t)src[i * 2 + 1] << 8);

        if (cp >= 0xD800 && cp <= 0xDBFF && i + 1 < units) {
            uint32_t lo = (uint32_t)src[(i + 1) * 2] |
                          ((uint32_t)src[(i + 1) * 2 + 1] << 8);
            if (lo >= 0xDC00 && lo <= 0xDFFF) {
                cp = 0x10000 + ((cp - 0xD800) << 10) + (lo - 0xDC00);
                i++;
            } else {
                cp = 0xFFFD;
            }
        } else if (cp >= 0xD800 && cp <= 0xDFFF) {
            cp = 0xFFFD;
        }

        if (cp < 0x80) {
            dst[n++] = (char)cp;
        } else if (cp < 0x800) {
            dst[n++] = (char)(0xC0 | (cp >> 6));
            dst[n++] = (char)(0x80 | (cp & 0x3F));
        } else if (cp < 0x10000) {
            dst[n++] = (char)(0xE0 | (cp >> 12));
            dst[n++] = (char)(0x80 | ((cp >> 6) & 0x3F));
            dst[n++] = (char)(0x80 | (cp & 0x3F));
        } else {
            dst[n++] = (char)(0xF0 | (cp >> 18));
            dst[n++] = (char)(0x80 | ((cp >> 12) & 0x3F));
            dst[n++] = (char)(0x80 | ((cp >> 6) & 0x3F));
            dst[n++] = (char)(0x80 | (cp & 0x3F));
        }
    }
    dst[n] = '\0';
    *out = dst;
    if (out_len != NULL)
        *out_len = (int)n;
    return 0;
}

/* Convert UTF-8 (used when the server sends a positive-length string) to
 * UTF-16LE.  Malformed input becomes U+FFFD. */
int fourd_utf8_to_utf16le(const unsigned char *src, size_t len,
                          unsigned char **out, int *units)
{
    unsigned char *dst;
    size_t i = 0;
    size_t n = 0;
    size_t max_units;

    if (out == NULL)
        return 1;
    *out = NULL;
    if (units != NULL)
        *units = 0;
    if (len > ((size_t)-1) / 4 - 5)
        return 1;
    max_units = len + 1;
    dst = (unsigned char *)malloc(max_units * 2 + 2);
    if (dst == NULL)
        return 1;

    while (i < len) {
        uint32_t cp;
        size_t need = 0;
        unsigned char b0 = src[i++];

        if (b0 < 0x80) {
            cp = b0;
        } else if ((b0 & 0xE0) == 0xC0) {
            cp = b0 & 0x1F;
            need = 1;
        } else if ((b0 & 0xF0) == 0xE0) {
            cp = b0 & 0x0F;
            need = 2;
        } else if ((b0 & 0xF8) == 0xF0) {
            cp = b0 & 0x07;
            need = 3;
        } else {
            cp = 0xFFFD;
        }

        if (need > 0) {
            size_t k;

            if (i + need > len) {
                cp = 0xFFFD;
            } else {
                for (k = 0; k < need; k++) {
                    unsigned char b = src[i + k];

                    if ((b & 0xC0) != 0x80) {
                        cp = 0xFFFD;
                        need = k;
                        break;
                    }
                    cp = (cp << 6) | (b & 0x3F);
                }
                if (cp <= 0x7F || (need == 1 && cp < 0x80) ||
                    (need == 2 && cp < 0x800) ||
                    (need == 3 && cp < 0x10000) ||
                    (cp >= 0xD800 && cp <= 0xDFFF) || cp > 0x10FFFF)
                    cp = 0xFFFD;
                i += need;
            }
        }

        if (cp <= 0xFFFF) {
            dst[n++] = (unsigned char)(cp & 0xFF);
            dst[n++] = (unsigned char)((cp >> 8) & 0xFF);
        } else {
            uint32_t v = cp - 0x10000;

            cp = 0xD800 + (v >> 10);
            dst[n++] = (unsigned char)(cp & 0xFF);
            dst[n++] = (unsigned char)((cp >> 8) & 0xFF);
            cp = 0xDC00 + (v & 0x3FF);
            dst[n++] = (unsigned char)(cp & 0xFF);
            dst[n++] = (unsigned char)((cp >> 8) & 0xFF);
        }
    }
    dst[n++] = 0;
    dst[n++] = 0;
    *out = dst;
    if (units != NULL)
        *units = (int)(n / 2 - 1);
    return 0;
}

void fourd_sleep_ms(unsigned int milliseconds)
{
#if defined(_WIN32)
    Sleep(milliseconds);
#else
    struct timespec ts;

    ts.tv_sec = (time_t)(milliseconds / 1000);
    ts.tv_nsec = (long)(milliseconds % 1000) * 1000000L;
    while (nanosleep(&ts, &ts) != 0 && errno == EINTR) {
        /* keep waiting */
    }
#endif
}
