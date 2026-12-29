/*
 * 4D SQL wire protocol implementation.
 *
 * The server expects a text command header followed by an optional binary
 * parameter block.  Every reply has a text header followed by a binary row
 * block.  All binary integers are little-endian.
 */
#include "fourd_int.h"
#include "base64.h"

#include <limits.h>

#define FOURD_MAX_CELL (256u * 1024u * 1024u)
#define FOURD_MAX_COLUMNS 100000u

/* ------------------------------------------------------------------ */
/* Internal state and command ids                                     */
/* ------------------------------------------------------------------ */
FOURD_INTERNAL *fourd_internal(FOURD *cnx)
{
    return cnx == NULL ? NULL : (FOURD_INTERNAL *)cnx->internal;
}

unsigned int fourd_next_command_id(FOURD *cnx)
{
    FOURD_INTERNAL *impl = fourd_internal(cnx);

    if (impl == NULL)
        return 1;
    impl->command_id++;
    if (impl->command_id == 0)
        impl->command_id = 1;
    return impl->command_id;
}

const char *fourd_protocol_version(FOURD *cnx)
{
    FOURD_INTERNAL *impl = fourd_internal(cnx);

    if (impl != NULL && impl->options.protocol_version != NULL &&
        impl->options.protocol_version[0] != '\0')
        return impl->options.protocol_version;
    return "13.0";
}

/* ------------------------------------------------------------------ */
/* Little-endian primitives                                           */
/* ------------------------------------------------------------------ */
static void fourd_put_u16(FOURD_BUF *buf, uint16_t value)
{
    unsigned char bytes[2];

    bytes[0] = (unsigned char)(value & 0xFF);
    bytes[1] = (unsigned char)((value >> 8) & 0xFF);
    fourd_buf_append(buf, bytes, sizeof(bytes));
}

static void fourd_put_u32(FOURD_BUF *buf, uint32_t value)
{
    unsigned char bytes[4];

    bytes[0] = (unsigned char)(value & 0xFF);
    bytes[1] = (unsigned char)((value >> 8) & 0xFF);
    bytes[2] = (unsigned char)((value >> 16) & 0xFF);
    bytes[3] = (unsigned char)((value >> 24) & 0xFF);
    fourd_buf_append(buf, bytes, sizeof(bytes));
}

static void fourd_put_u64(FOURD_BUF *buf, uint64_t value)
{
    unsigned char bytes[8];
    int i;

    for (i = 0; i < 8; i++)
        bytes[i] = (unsigned char)((value >> (i * 8)) & 0xFF);
    fourd_buf_append(buf, bytes, sizeof(bytes));
}

static uint16_t fourd_get_u16(const unsigned char *p)
{
    return (uint16_t)((uint16_t)p[0] | ((uint16_t)p[1] << 8));
}

static uint32_t fourd_get_u32(const unsigned char *p)
{
    return (uint32_t)((uint32_t)p[0] | ((uint32_t)p[1] << 8) |
                      ((uint32_t)p[2] << 16) | ((uint32_t)p[3] << 24));
}

static uint64_t fourd_get_u64(const unsigned char *p)
{
    uint64_t value = 0;
    int i;

    for (i = 7; i >= 0; i--)
        value = (value << 8) | p[i];
    return value;
}

/* ------------------------------------------------------------------ */
/* Value copying and freeing                                          */
/* ------------------------------------------------------------------ */
void fourd_free_value(FOURD_TYPE type, void *value)
{
    if (value == NULL)
        return;
    switch (type) {
    case VK_TEXT:
    case VK_STRING: {
        FOURD_STRING *s = (FOURD_STRING *)value;

        free(s->data);
        free(s);
        break;
    }
    case VK_BLOB:
    case VK_IMAGE:
    case VK_BLOB_OBJ: {
        FOURD_BLOB *b = (FOURD_BLOB *)value;

        free(b->data);
        free(b);
        break;
    }
    case VK_FLOAT: {
        FOURD_FLOAT *f = (FOURD_FLOAT *)value;

        free(f->data);
        free(f);
        break;
    }
    default:
        free(value);
        break;
    }
}

void *fourd_copy_value(FOURD_TYPE type, const void *value)
{
    if (value == NULL)
        return NULL;

    switch (type) {
    case VK_BOOLEAN:
    case VK_BYTE:
    case VK_WORD: {
        void *copy = malloc(2);

        if (copy != NULL)
            memcpy(copy, value, 2);
        return copy;
    }
    case VK_LONG: {
        void *copy = malloc(4);

        if (copy != NULL)
            memcpy(copy, value, 4);
        return copy;
    }
    case VK_LONG8:
    case VK_REAL:
    case VK_DURATION:
    case VK_TIME:
    case VK_TIMESTAMP: {
        void *copy = malloc(8);

        if (copy != NULL)
            memcpy(copy, value, 8);
        return copy;
    }
    case VK_FLOAT: {
        const FOURD_FLOAT *src = (const FOURD_FLOAT *)value;
        FOURD_FLOAT *copy;

        if (src->data_length < 0)
            return NULL;
        copy = (FOURD_FLOAT *)calloc(1, sizeof(FOURD_FLOAT));
        if (copy == NULL)
            return NULL;
        copy->exp = src->exp;
        copy->sign = src->sign;
        copy->data_length = src->data_length;
        if (src->data_length > 0) {
            copy->data = malloc((size_t)src->data_length);
            if (copy->data == NULL) {
                free(copy);
                return NULL;
            }
            memcpy(copy->data, src->data, (size_t)src->data_length);
        }
        return copy;
    }
    case VK_TEXT:
    case VK_STRING: {
        const FOURD_STRING *src = (const FOURD_STRING *)value;
        FOURD_STRING *copy;
        size_t bytes;

        if (src->length < 0 || src->data == NULL)
            return NULL;
        bytes = (size_t)src->length * 2;
        copy = (FOURD_STRING *)calloc(1, sizeof(FOURD_STRING));
        if (copy == NULL)
            return NULL;
        copy->length = src->length;
        copy->data = (unsigned char *)calloc(1, bytes + 2);
        if (copy->data == NULL) {
            free(copy);
            return NULL;
        }
        if (bytes > 0)
            memcpy(copy->data, src->data, bytes);
        return copy;
    }
    case VK_BLOB:
    case VK_IMAGE:
    case VK_BLOB_OBJ: {
        const FOURD_BLOB *src = (const FOURD_BLOB *)value;
        FOURD_BLOB *copy;

        if (src->length < 0 || (src->length > 0 && src->data == NULL))
            return NULL;
        copy = (FOURD_BLOB *)calloc(1, sizeof(FOURD_BLOB));
        if (copy == NULL)
            return NULL;
        copy->length = src->length;
        copy->data = calloc(1, src->length > 0 ? (size_t)src->length : 1);
        if (copy->data == NULL) {
            free(copy);
            return NULL;
        }
        if (src->length > 0)
            memcpy(copy->data, src->data, (size_t)src->length);
        return copy;
    }
    case VK_UNKNOW:
        return NULL;
    }
    return NULL;
}

void fourd_result_clear_data(FOURD_RESULT *res)
{
    unsigned int i;
    unsigned int count;

    if (res == NULL)
        return;
    if (res->elmt == NULL) {
        res->row_count_sent = 0;
        return;
    }
    count = res->row_type.nbColumn * res->row_count_sent;
    for (i = 0; i < count; i++) {
        if (res->elmt[i].null == 0 && res->elmt[i].pValue != NULL)
            fourd_free_value(res->elmt[i].type, res->elmt[i].pValue);
    }
    free(res->elmt);
    res->elmt = NULL;
    res->row_count_sent = 0;
}

void fourd_result_clear_columns(FOURD_RESULT *res)
{
    if (res == NULL)
        return;
    free(res->row_type.Column);
    res->row_type.Column = NULL;
    res->row_type.nbColumn = 0;
}

/* ------------------------------------------------------------------ */
/* Parameter serialization                                            */
/* ------------------------------------------------------------------ */
int fourd_serialize_value(FOURD_BUF *buf, FOURD_TYPE type, const void *value)
{
    if (value == NULL)
        return 1;

    switch (type) {
    case VK_BOOLEAN:
        fourd_put_u16(buf, (uint16_t)(*(const FOURD_BOOLEAN *)value));
        return 0;
    case VK_BYTE:
        fourd_put_u16(buf, (uint16_t)(*(const FOURD_BYTE *)value));
        return 0;
    case VK_WORD:
        fourd_put_u16(buf, (uint16_t)(*(const FOURD_WORD *)value));
        return 0;
    case VK_LONG:
        fourd_put_u32(buf, (uint32_t)(*(const FOURD_LONG *)value));
        return 0;
    case VK_LONG8:
        fourd_put_u64(buf, (uint64_t)(*(const FOURD_LONG8 *)value));
        return 0;
    case VK_DURATION:
        fourd_put_u64(buf, (uint64_t)(*(const FOURD_DURATION *)value));
        return 0;
    case VK_REAL: {
        uint64_t bits = 0;

        memcpy(&bits, value, 8);
        fourd_put_u64(buf, bits);
        return 0;
    }
    case VK_TIME:
    case VK_TIMESTAMP: {
        const FOURD_TIMESTAMP *ts = (const FOURD_TIMESTAMP *)value;

        fourd_put_u16(buf, (uint16_t)ts->year);
        fourd_buf_append_char(buf, (char)ts->mounth);
        fourd_buf_append_char(buf, (char)ts->day);
        fourd_put_u32(buf, (uint32_t)ts->milli);
        return 0;
    }
    case VK_FLOAT: {
        const FOURD_FLOAT *f = (const FOURD_FLOAT *)value;

        if (f->data_length < 0)
            return 1;
        fourd_put_u32(buf, (uint32_t)f->exp);
        fourd_buf_append_char(buf, (char)f->sign);
        fourd_put_u32(buf, (uint32_t)f->data_length);
        return fourd_buf_append(buf, f->data, (size_t)f->data_length);
    }
    case VK_TEXT:
    case VK_STRING: {
        const FOURD_STRING *s = (const FOURD_STRING *)value;

        if (s->length < 0 || (s->length > 0 && s->data == NULL))
            return 1;
        fourd_put_u32(buf, (uint32_t)(-(int32_t)s->length));
        return fourd_buf_append(buf, s->data, (size_t)s->length * 2);
    }
    case VK_BLOB:
    case VK_IMAGE:
    case VK_BLOB_OBJ: {
        const FOURD_BLOB *b = (const FOURD_BLOB *)value;

        if (b->length < 0 || (b->length > 0 && b->data == NULL))
            return 1;
        fourd_put_u32(buf, (uint32_t)b->length);
        return fourd_buf_append(buf, b->data, (size_t)b->length);
    }
    case VK_UNKNOW:
        return 1;
    }
    return 1;
}

/* ------------------------------------------------------------------ */
/* Header helpers                                                     */
/* ------------------------------------------------------------------ */
static int fourd_ascii_ncasecmp(const char *a, const char *b, size_t n)
{
    size_t i;

    for (i = 0; i < n; i++) {
        unsigned char ca = (unsigned char)a[i];
        unsigned char cb = (unsigned char)b[i];

        if (ca >= 'A' && ca <= 'Z')
            ca = (unsigned char)(ca - 'A' + 'a');
        if (cb >= 'A' && cb <= 'Z')
            cb = (unsigned char)(cb - 'A' + 'a');
        if (ca != cb)
            return (int)ca - (int)cb;
        if (ca == '\0')
            return 0;
    }
    return 0;
}

static char *fourd_header_dup(const char *headers, const char *name,
                              size_t *out_len)
{
    const char *line;
    size_t name_len;

    if (headers == NULL || name == NULL)
        return NULL;
    name_len = strlen(name);
    line = headers;
    while (*line != '\0') {
        const char *eol = strchr(line, '\n');
        const char *end = eol != NULL ? eol : line + strlen(line);
        const char *colon = memchr(line, ':', (size_t)(end - line));
        const char *value;
        const char *value_end;
        char *copy;
        size_t length;

        if (colon != NULL) {
            const char *key_end = colon;

            while (key_end > line &&
                   (key_end[-1] == ' ' || key_end[-1] == '\t'))
                key_end--;
            if ((size_t)(key_end - line) == name_len &&
                fourd_ascii_ncasecmp(line, name, name_len) == 0) {
                value = colon + 1;
                while (value < end && (*value == ' ' || *value == '\t'))
                    value++;
                value_end = end;
                while (value_end > value &&
                       (value_end[-1] == ' ' || value_end[-1] == '\t' ||
                        value_end[-1] == '\r'))
                    value_end--;
                length = (size_t)(value_end - value);
                copy = (char *)malloc(length + 1);
                if (copy == NULL)
                    return NULL;
                memcpy(copy, value, length);
                copy[length] = '\0';
                if (out_len != NULL)
                    *out_len = length;
                return copy;
            }
        }
        if (eol == NULL)
            break;
        line = eol + 1;
    }
    return NULL;
}

int fourd_get_header(const char *headers, const char *name, char *value,
                     size_t value_size)
{
    char *copy = fourd_header_dup(headers, name, NULL);

    if (copy == NULL)
        return 0;
    if (value != NULL && value_size > 0) {
        snprintf(value, value_size, "%s", copy);
        free(copy);
        return 1;
    }
    free(copy);
    return 1;
}

static char *fourd_b64_encode(const unsigned char *data, size_t len,
                              int *out_len)
{
    if (len > (size_t)INT_MAX) {
        if (out_len != NULL)
            *out_len = 0;
        return NULL;
    }
    return (char *)fourd_base64_encode(data, (int)len, out_len);
}

static unsigned char *fourd_b64_decode(const char *data, size_t len,
                                       int *out_len)
{
    if (len > (size_t)INT_MAX) {
        if (out_len != NULL)
            *out_len = 0;
        return NULL;
    }
    return fourd_base64_decode((const unsigned char *)data, (int)len, out_len);
}

/* Return the next word of a space-separated list, or NULL at its end. */
static const char *fourd_next_word(const char **list, size_t *length)
{
    const char *start = *list;
    const char *end;

    while (*start == ' ' || *start == '\t')
        start++;
    end = start;
    while (*end != '\0' && *end != ' ' && *end != '\t')
        end++;
    *list = end;
    *length = (size_t)(end - start);
    return end > start ? start : NULL;
}

/* Return word `index` of a header, or NULL. */
static const char *fourd_word_at(const char *list, unsigned int index)
{
    const char *word;
    size_t length;

    if (list == NULL)
        return NULL;
    do {
        word = fourd_next_word(&list, &length);
    } while (word != NULL && index-- > 0);
    return word;
}

/* The names of all columns in the reply; `skip` of them belong to earlier
 * statements. */
static void fourd_parse_aliases(const char *raw, FOURD_COLUMN *columns,
                                unsigned int skip, unsigned int count)
{
    const char *p = raw;
    unsigned int i;

    if (raw == NULL)
        return;
    for (i = 0; i < skip + count; i++) {
        const char *start;
        const char *end;
        size_t length;

        while (*p == ' ' || *p == '\t')
            p++;
        if (*p == '\0')
            break;
        if (*p == '[') {
            start = ++p;
            while (*p != '\0' && *p != ']')
                p++;
            end = p;
            if (*p == ']')
                p++;
        } else {
            start = p;
            while (*p != '\0' && *p != ' ' && *p != '\t')
                p++;
            end = p;
        }
        if (i < skip)
            continue;
        length = (size_t)(end - start);
        if (length >= MAX_LENGTH_COLUMN_NAME)
            length = MAX_LENGTH_COLUMN_NAME - 1;
        memcpy(columns[i - skip].sColumnName, start, length);
        columns[i - skip].sColumnName[length] = '\0';
    }
}

static int fourd_parse_column_types(const char *raw, FOURD_COLUMN *columns,
                                    unsigned int count)
{
    const char *p = raw;
    unsigned int i;

    if (raw == NULL)
        return 1;
    for (i = 0; i < count; i++) {
        char token[64];
        size_t length;
        const char *start = fourd_next_word(&p, &length);

        if (start == NULL || length >= sizeof(token))
            return 1;
        memcpy(token, start, length);
        token[length] = '\0';
        columns[i].type = typeFromString(token);
        if (columns[i].type == VK_UNKNOW)
            return 1;
        snprintf(columns[i].sType, sizeof(columns[i].sType), "%s", token);
    }
    return 0;
}

/*
 * Work out which part of the reply to a query describes its rows.
 *
 * A query may hold several statements.  4D runs them all, and its reply has
 * one header that lists the types, column counts and row counts of all of
 * them, but only the rows of the last one follow.  Sets *skip and *count to
 * the columns of earlier statements and of the last one.
 */
static int fourd_parse_result_shape(FOURD_INTERNAL *impl, FOURD_RESULT *res,
                                    const char *headers, unsigned int *skip,
                                    unsigned int *count)
{
    char *commands = fourd_header_dup(headers, "Command-Count", NULL);
    char *types = fourd_header_dup(headers, "Result-Type", NULL);
    char *columns = fourd_header_dup(headers, "Column-Count", NULL);
    char *rows = fourd_header_dup(headers, "Row-Count", NULL);
    char *updateable = fourd_header_dup(headers, "Column-Updateability", NULL);
    unsigned long total = commands != NULL ? strtoul(commands, NULL, 10) : 1;
    unsigned int last;
    unsigned int i;
    unsigned long before = 0;
    const char *type;
    const char *row_count;
    const char *own = NULL;
    const char *p;
    size_t length;
    int status = 1;

    *skip = 0;
    *count = 0;
    if (total == 0)
        total = 1;
    if (total > FOURD_MAX_COLUMNS)
        goto done;
    last = (unsigned int)total - 1;
    impl->command_count = (unsigned int)total;

    type = fourd_word_at(types, last);
    row_count = fourd_word_at(rows, last);
    p = columns;
    for (i = 0; p != NULL && i <= last; i++) {
        own = fourd_next_word(&p, &length);
        if (own == NULL)
            break;
        if (i < last)
            before += strtoul(own, NULL, 10);
        if (before > FOURD_MAX_COLUMNS)
            goto done;
    }
    if (last > 0 && (type == NULL || row_count == NULL || own == NULL))
        goto done;
    if (own != NULL) {
        unsigned long own_count = strtoul(own, NULL, 10);

        if (own_count > FOURD_MAX_COLUMNS)
            goto done;
        *count = (unsigned int)own_count;
    }
    *skip = (unsigned int)before;

    if (type != NULL)
        res->resultType = resultTypeFromString(type);
    if (row_count != NULL)
        res->row_count = (unsigned int)strtoul(row_count, NULL, 10);
    if (updateable != NULL) {
        unsigned int words = 0;
        unsigned int first;

        /* Only the columns of result sets are listed. */
        for (p = updateable; fourd_next_word(&p, &length) != NULL;)
            words++;
        first = last > 0 && words > *count ? words - *count : 0;
        p = fourd_word_at(updateable, first);
        res->updateability = p != NULL && strchr(p, 'Y') != NULL;
    }
    status = 0;

done:
    free(commands);
    free(types);
    free(columns);
    free(rows);
    free(updateable);
    return status;
}

static int fourd_status_line_ok(const char *line)
{
    const char *p = line;

    while (*p >= '0' && *p <= '9')
        p++;
    while (*p == ' ' || *p == '\t')
        p++;
    if (fourd_ascii_ncasecmp(p, "OK", 2) == 0 &&
        (p[2] == '\0' || p[2] == ' ' || p[2] == '\t'))
        return 1;
    if (fourd_ascii_ncasecmp(p, "ERROR", 5) == 0)
        return 0;
    return -1;
}

int fourd_protocol_read_header(FOURD *cnx, FOURD_RESULT *res)
{
    FOURD_BUF headers;
    FOURD_BUF line;
    char *status_line = NULL;
    int ok = -1;
    FOURD_INTERNAL *impl = fourd_internal(cnx);

    if (cnx == NULL || res == NULL || impl == NULL)
        return FOURD_ERROR;

    impl->out_of_step = 1;
    impl->command_count = 1;
    res->status = FOURD_OK;
    res->error_code = 0;
    res->error_string[0] = '\0';

    fourd_buf_init(&headers);
    fourd_buf_init(&line);
    for (;;) {
        if (fourd_io_read_line(cnx, &line) != FOURD_OK) {
            fourd_result_set_error(res, cnx->error_code,
                                   cnx->error_string[0] != '\0'
                                       ? cnx->error_string
                                       : "I/O error while reading response");
            fourd_buf_free(&headers);
            fourd_buf_free(&line);
            free(status_line);
            return FOURD_ERROR;
        }
        if (line.len == 0)
            break;
        if (status_line == NULL)
            status_line = fourd_buf_detach_string(&line);
        if (fourd_buf_append(&headers, line.data, line.len) != 0 ||
            fourd_buf_append_char(&headers, '\n') != 0) {
            fourd_result_set_error(res, -1, "out of memory");
            fourd_buf_free(&headers);
            fourd_buf_free(&line);
            free(status_line);
            return FOURD_ERROR;
        }
    }
    fourd_buf_free(&line);

    if (status_line == NULL) {
        fourd_result_set_error(res, -1, "empty response from 4D SQL server");
        fourd_buf_free(&headers);
        return FOURD_ERROR;
    }
    ok = fourd_status_line_ok(status_line);
    if (ok < 0) {
        fourd_result_set_errorf(res, -1, "unexpected response line: %s",
                                status_line);
        fourd_set_error(cnx, res->error_code, res->error_string);
        free(status_line);
        fourd_buf_free(&headers);
        return FOURD_ERROR;
    }

    snprintf(res->header, sizeof(res->header), "%s",
             headers.data != NULL ? headers.data : "");
    res->header_size = (unsigned int)strlen(res->header);

    if (!ok) {
        char *code_text = fourd_header_dup(headers.data, "Error-Code", NULL);
        char *description = NULL;
        char *description64 =
            fourd_header_dup(headers.data, "Error-Description-Base64", NULL);
        FOURD_LONG8 code = -1;

        if (code_text != NULL) {
            code = (FOURD_LONG8)strtoll(code_text, NULL, 10);
            free(code_text);
        }
        if (description64 != NULL) {
            int length = 0;
            unsigned char *decoded =
                fourd_b64_decode(description64, strlen(description64), &length);

            free(description64);
            if (decoded != NULL) {
                decoded[length] = '\0';
                description = (char *)decoded;
            }
        }
        if (description == NULL)
            description =
                fourd_header_dup(headers.data, "Error-Description", NULL);
        if (description == NULL)
            description =
                fourd_header_dup(headers.data, "Error-Message", NULL);
        fourd_result_set_error(res, code,
                               description != NULL
                                   ? description
                                   : "4D SQL server returned an error");
        fourd_set_error(cnx, res->error_code, res->error_string);
        impl->out_of_step = 0;
        free(description);
        free(status_line);
        fourd_buf_free(&headers);
        return FOURD_ERROR;
    }

    {
        char value[256];

        if (fourd_get_header(headers.data, "Statement-ID", value,
                             sizeof(value)))
            res->id_statement = atoi(value);
        if (fourd_get_header(headers.data, "Command-Index", value,
                             sizeof(value)))
            res->id_commande = atoi(value);
        if (fourd_get_header(headers.data, "Row-Count-Sent", value,
                             sizeof(value)))
            res->row_count_sent = (unsigned int)strtoul(value, NULL, 10);
    }

    {
        unsigned int skip;
        unsigned int count;

        if (fourd_parse_result_shape(impl, res, headers.data, &skip,
                                     &count) != 0) {
            fourd_result_set_error(res, -1,
                                   "cannot make sense of the reply header; "
                                   "the connection was closed");
            free(status_line);
            fourd_buf_free(&headers);
            /* The length of what follows is unknown. */
            fourd_socket_disconnect(cnx);
            fourd_set_error(cnx, res->error_code, res->error_string);
            return FOURD_ERROR;
        }
        if (count > 0) {
            char *types =
                fourd_header_dup(headers.data, "Column-Types", NULL);
            FOURD_COLUMN *columns;
            char *aliases;

            if (types == NULL) {
                fourd_result_set_error(res, -1,
                                       "response has no column types");
                fourd_set_error(cnx, res->error_code,
                                res->error_string);
                free(status_line);
                fourd_buf_free(&headers);
                return FOURD_ERROR;
            }
            columns = (FOURD_COLUMN *)calloc(count, sizeof(FOURD_COLUMN));
            if (columns == NULL ||
                fourd_parse_column_types(fourd_word_at(types, skip),
                                         columns, count) != 0) {
                free(columns);
                free(types);
                fourd_result_set_error(res, -1,
                                       "invalid column type list");
                fourd_set_error(cnx, res->error_code,
                                res->error_string);
                free(status_line);
                fourd_buf_free(&headers);
                return FOURD_ERROR;
            }

            aliases = fourd_header_dup(
                headers.data, "Column-Aliases-Base64", NULL);
            if (aliases != NULL) {
                int length = 0;
                unsigned char *decoded =
                    fourd_b64_decode(aliases, strlen(aliases), &length);

                free(aliases);
                if (decoded != NULL) {
                    decoded[length] = '\0';
                    fourd_parse_aliases((char *)decoded, columns, skip,
                                        count);
                    free(decoded);
                }
            } else {
                aliases =
                    fourd_header_dup(headers.data, "Column-Aliases", NULL);
                if (aliases != NULL) {
                    fourd_parse_aliases(aliases, columns, skip, count);
                    free(aliases);
                }
            }

            fourd_result_clear_columns(res);
            res->row_type.Column = columns;
            res->row_type.nbColumn = count;
            free(types);
        }
    }

    impl->out_of_step = 0;
    free(status_line);
    fourd_buf_free(&headers);
    return FOURD_OK;
}

/* ------------------------------------------------------------------ */
/* Cell and row decoding                                              */
/* ------------------------------------------------------------------ */
static int fourd_parse_cell_value(FOURD *cnx, FOURD_TYPE type, void **out)
{
    unsigned char b[16];
    int32_t signed_length;
    uint32_t length;

    *out = NULL;

    switch (type) {
    case VK_BOOLEAN:
    case VK_BYTE:
    case VK_WORD: {
        void *value;

        if (fourd_io_read_exact(cnx, b, 2) != FOURD_OK)
            return FOURD_ERROR;
        value = malloc(2);
        if (value == NULL)
            return FOURD_ERROR;
        memcpy(value, b, 2);
        *out = value;
        return FOURD_OK;
    }
    case VK_LONG: {
        void *value;

        if (fourd_io_read_exact(cnx, b, 4) != FOURD_OK)
            return FOURD_ERROR;
        value = malloc(4);
        if (value == NULL)
            return FOURD_ERROR;
        memcpy(value, b, 4);
        *out = value;
        return FOURD_OK;
    }
    case VK_LONG8:
    case VK_DURATION: {
        void *value;

        if (fourd_io_read_exact(cnx, b, 8) != FOURD_OK)
            return FOURD_ERROR;
        value = malloc(8);
        if (value == NULL)
            return FOURD_ERROR;
        memcpy(value, b, 8);
        *out = value;
        return FOURD_OK;
    }
    case VK_REAL: {
        uint64_t bits;
        double d;
        void *value;

        if (fourd_io_read_exact(cnx, b, 8) != FOURD_OK)
            return FOURD_ERROR;
        bits = fourd_get_u64(b);
        memcpy(&d, &bits, sizeof(d));
        value = malloc(sizeof(d));
        if (value == NULL)
            return FOURD_ERROR;
        memcpy(value, &d, sizeof(d));
        *out = value;
        return FOURD_OK;
    }
    case VK_TIME:
    case VK_TIMESTAMP: {
        FOURD_TIMESTAMP *ts;

        if (fourd_io_read_exact(cnx, b, 8) != FOURD_OK)
            return FOURD_ERROR;
        ts = (FOURD_TIMESTAMP *)calloc(1, sizeof(*ts));
        if (ts == NULL)
            return FOURD_ERROR;
        ts->year = (int16_t)fourd_get_u16(b);
        ts->mounth = (char)b[2];
        ts->day = (char)b[3];
        ts->milli = fourd_get_u32(b + 4);
        *out = ts;
        return FOURD_OK;
    }
    case VK_FLOAT: {
        FOURD_FLOAT *f;

        if (fourd_io_read_exact(cnx, b, 9) != FOURD_OK)
            return FOURD_ERROR;
        signed_length = (int32_t)fourd_get_u32(b + 5);
        if (signed_length < 0 ||
            (uint32_t)signed_length > FOURD_MAX_CELL) {
            fourd_set_error(cnx, -1, "invalid FLOAT payload length");
            return FOURD_ERROR;
        }
        f = (FOURD_FLOAT *)calloc(1, sizeof(*f));
        if (f == NULL)
            return FOURD_ERROR;
        f->exp = (int32_t)fourd_get_u32(b);
        f->sign = (char)b[4];
        f->data_length = signed_length;
        if (signed_length > 0) {
            f->data = malloc((size_t)signed_length);
            if (f->data == NULL) {
                free(f);
                return FOURD_ERROR;
            }
            if (fourd_io_read_exact(cnx, f->data, (size_t)signed_length) !=
                FOURD_OK) {
                free(f->data);
                free(f);
                return FOURD_ERROR;
            }
        }
        *out = f;
        return FOURD_OK;
    }
    case VK_TEXT:
    case VK_STRING: {
        FOURD_STRING *s;

        if (fourd_io_read_exact(cnx, b, 4) != FOURD_OK)
            return FOURD_ERROR;
        signed_length = (int32_t)fourd_get_u32(b);

        if (signed_length < 0) {
            uint64_t units = (uint64_t)(-(int64_t)signed_length);
            size_t bytes;

            if (units > FOURD_MAX_CELL / 2) {
                fourd_set_error(cnx, -1, "invalid STRING payload length");
                return FOURD_ERROR;
            }
            bytes = (size_t)units * 2;
            s = (FOURD_STRING *)calloc(1, sizeof(*s));
            if (s == NULL)
                return FOURD_ERROR;
            s->length = (int32_t)units;
            s->data = (unsigned char *)calloc(1, bytes + 2);
            if (s->data == NULL) {
                free(s);
                return FOURD_ERROR;
            }
            if (bytes > 0 &&
                fourd_io_read_exact(cnx, s->data, bytes) != FOURD_OK) {
                free(s->data);
                free(s);
                return FOURD_ERROR;
            }
            *out = s;
            return FOURD_OK;
        }

        /* Positive length: UTF-8 bytes.  Convert to the UTF-16LE form used
         * by the public FOURD_STRING API. */
        length = (uint32_t)signed_length;
        if (length > FOURD_MAX_CELL) {
            fourd_set_error(cnx, -1, "invalid STRING payload length");
            return FOURD_ERROR;
        }
        {
            unsigned char *raw = NULL;
            unsigned char *utf16 = NULL;
            int units = 0;

            if (length > 0) {
                raw = (unsigned char *)malloc((size_t)length + 1);
                if (raw == NULL)
                    return FOURD_ERROR;
                if (fourd_io_read_exact(cnx, raw, (size_t)length) !=
                    FOURD_OK) {
                    free(raw);
                    return FOURD_ERROR;
                }
                raw[length] = '\0';
            }
            if (fourd_utf8_to_utf16le(raw, (size_t)length, &utf16,
                                      &units) != 0) {
                free(raw);
                return FOURD_ERROR;
            }
            free(raw);
            s = (FOURD_STRING *)calloc(1, sizeof(*s));
            if (s == NULL) {
                free(utf16);
                return FOURD_ERROR;
            }
            s->length = (int32_t)units;
            s->data = utf16;
            *out = s;
            return FOURD_OK;
        }
    }
    case VK_BLOB:
    case VK_IMAGE:
    case VK_BLOB_OBJ: {
        FOURD_BLOB *blob;

        if (fourd_io_read_exact(cnx, b, 4) != FOURD_OK)
            return FOURD_ERROR;
        signed_length = (int32_t)fourd_get_u32(b);
        if (signed_length < 0 ||
            (uint32_t)signed_length > FOURD_MAX_CELL) {
            fourd_set_error(cnx, -1, "invalid BLOB payload length");
            return FOURD_ERROR;
        }
        blob = (FOURD_BLOB *)calloc(1, sizeof(*blob));
        if (blob == NULL)
            return FOURD_ERROR;
        blob->length = signed_length;
        blob->data = calloc(1, signed_length > 0 ? (size_t)signed_length : 1);
        if (blob->data == NULL) {
            free(blob);
            return FOURD_ERROR;
        }
        if (signed_length > 0 &&
            fourd_io_read_exact(cnx, blob->data, (size_t)signed_length) !=
                FOURD_OK) {
            free(blob->data);
            free(blob);
            return FOURD_ERROR;
        }
        *out = blob;
        return FOURD_OK;
    }
    default:
        fourd_set_errorf(cnx, -1, "unsupported column type %s",
                         stringFromType(type));
        return FOURD_ERROR;
    }
}

static void fourd_free_element_array(const FOURD_ROW_TYPE *row_type,
                                     FOURD_ELEMENT *elmt,
                                     unsigned int row_count_sent)
{
    unsigned int i;
    unsigned int count;

    if (elmt == NULL)
        return;
    count = row_type->nbColumn * row_count_sent;
    for (i = 0; i < count; i++) {
        if (elmt[i].null == 0 && elmt[i].pValue != NULL)
            fourd_free_value(elmt[i].type, elmt[i].pValue);
    }
    free(elmt);
}

/*
 * 0xFF in place of a row or cell means that the server could not go on.  An
 * error code follows and ends the reply, whatever the number of rows that the
 * header promised, so the connection stays usable.
 */
#define FOURD_STATUS_ABORTED 0xFF

static int fourd_parse_aborted(FOURD *cnx, FOURD_RESULT *res, unsigned int row)
{
    unsigned char code[4];
    int error;

    if (fourd_io_read_exact(cnx, code, sizeof(code)) != FOURD_OK) {
        fourd_result_set_error(res, cnx->error_code, cnx->error_string);
        return FOURD_ERROR;
    }
    fourd_internal(cnx)->out_of_step = 0;
    error = (int)(int32_t)fourd_get_u32(code);
    fourd_result_set_errorf(res, error != 0 ? error : -1,
                            "4D SQL server failed to send row %u%s",
                            res->first_row + row + 1,
                            error == 1220 ? ": failed to load record" : "");
    return FOURD_ERROR;
}

/* Reads the rows that follow a header.  Leaves the connection marked as out of
 * step if it fails in any way but the server's own. */
static int fourd_parse_rows(FOURD *cnx, FOURD_RESULT *res,
                            const FOURD_ROW_TYPE *row_type)
{
    unsigned int nb_row = res->row_count_sent;
    unsigned int nb_col = row_type != NULL ? row_type->nbColumn : 0;
    unsigned int row;
    unsigned int col;
    unsigned int total;

    if (nb_row == 0)
        return FOURD_OK;
    if (nb_col == 0) {
        fourd_result_set_error(res, -1, "result set has no column metadata");
        return FOURD_ERROR;
    }
    if (nb_col > (unsigned int)-1 / nb_row) {
        fourd_result_set_error(res, -1, "result set is too large");
        return FOURD_ERROR;
    }
    total = nb_col * nb_row;
    if (total > FOURD_MAX_CELL / sizeof(FOURD_ELEMENT)) {
        fourd_result_set_error(res, -1, "result set is too large");
        return FOURD_ERROR;
    }
    res->elmt = (FOURD_ELEMENT *)calloc(total, sizeof(FOURD_ELEMENT));
    if (res->elmt == NULL) {
        fourd_result_set_error(res, -1, "out of memory");
        return FOURD_ERROR;
    }

    for (row = 0; row < nb_row; row++) {
        if (res->updateability) {
            unsigned char status;

            if (fourd_io_read_exact(cnx, &status, 1) != FOURD_OK) {
                fourd_result_set_error(res, cnx->error_code,
                                       cnx->error_string);
                goto fail;
            }
            if (status == '1') {
                unsigned char unused[4];

                if (fourd_io_read_exact(cnx, unused, 4) != FOURD_OK) {
                    fourd_result_set_error(res, cnx->error_code,
                                           cnx->error_string);
                    goto fail;
                }
            } else if (status == '2') {
                unsigned char code[4];

                (void)fourd_io_read_exact(cnx, code, 4);
                fourd_result_set_error(res, -1,
                                       "server reported an error for a row");
                goto fail;
            } else if (status == FOURD_STATUS_ABORTED) {
                (void)fourd_parse_aborted(cnx, res, row);
                goto fail;
            } else if (status != '0') {
                fourd_result_set_errorf(res, -1,
                                        "unexpected row status 0x%02x",
                                        status);
                goto fail;
            }
        }

        for (col = 0; col < nb_col; col++) {
            FOURD_ELEMENT *element = &res->elmt[row * nb_col + col];
            unsigned char status;

            element->type = row_type->Column[col].type;
            element->null = 1;
            if (fourd_io_read_exact(cnx, &status, 1) != FOURD_OK) {
                fourd_result_set_error(res, cnx->error_code,
                                       cnx->error_string);
                goto fail;
            }
            if (status == '0') {
                element->null = 1;
            } else if (status == '1') {
                element->null = 0;
                if (fourd_parse_cell_value(cnx, element->type,
                                           &element->pValue) != FOURD_OK) {
                    fourd_result_set_error(
                        res, cnx->error_code,
                        cnx->error_string[0] != '\0'
                            ? cnx->error_string
                            : "cannot decode cell value");
                    goto fail;
                }
            } else if (status == '2') {
                unsigned char code[4];

                (void)fourd_io_read_exact(cnx, code, 4);
                fourd_result_set_errorf(
                    res, (FOURD_LONG8)(int32_t)fourd_get_u32(code),
                    "server reported an error for cell (row %u, column %u)",
                    row + 1, col + 1);
                goto fail;
            } else if (status == FOURD_STATUS_ABORTED) {
                (void)fourd_parse_aborted(cnx, res, row);
                goto fail;
            } else {
                fourd_result_set_errorf(res, -1,
                                        "unexpected cell status 0x%02x",
                                        status);
                goto fail;
            }
        }
    }
    return FOURD_OK;

fail:
    fourd_free_element_array(row_type, res->elmt, nb_row);
    res->elmt = NULL;
    res->row_count_sent = 0;
    return FOURD_ERROR;
}

static int fourd_parse_update_count(FOURD *cnx, FOURD_RESULT *res)
{
    unsigned int count = res->row_count_sent == 0 ? 1 : res->row_count_sent;
    unsigned int i;
    FOURD_LONG8 total = 0;
    unsigned char b[8];
    /* After several statements, the count of the last one is repeated for
     * every row of the first one, or missing if that has none. */
    int several = fourd_internal(cnx)->command_count > 1;

    if (several && res->row_count_sent == 0) {
        cnx->updated_row = -1;
        return FOURD_OK;
    }

    if (count > 1000000) {
        fourd_result_set_error(res, -1, "too many update-count rows");
        return FOURD_ERROR;
    }
    for (i = 0; i < count; i++) {
        if (fourd_io_read_exact(cnx, b, 8) != FOURD_OK) {
            fourd_result_set_error(res, cnx->error_code, cnx->error_string);
            return FOURD_ERROR;
        }
        total = (several ? 0 : total) + (FOURD_LONG8)fourd_get_u64(b);
    }
    cnx->updated_row = total;
    return FOURD_OK;
}

/* ------------------------------------------------------------------ */
/* Protocol commands                                                  */
/* ------------------------------------------------------------------ */
int fourd_protocol_login(FOURD *cnx, const char *user, const char *password,
                         const char *image_type)
{
    FOURD_RESULT result;
    FOURD_BUF request;
    char *user_b64 = NULL;
    char *password_b64 = NULL;
    int length = 0;
    int status;

    if (cnx == NULL)
        return FOURD_ERROR;
    if (user == NULL)
        user = "";
    if (password == NULL)
        password = "";
    if (image_type == NULL)
        image_type = DEFAULT_IMAGE_TYPE;

    user_b64 = fourd_b64_encode((const unsigned char *)user, strlen(user),
                                &length);
    if (user_b64 == NULL) {
        fourd_set_error(cnx, -1, "cannot encode user name");
        return FOURD_ERROR;
    }
    password_b64 =
        fourd_b64_encode((const unsigned char *)password, strlen(password),
                         &length);
    if (password_b64 == NULL) {
        free(user_b64);
        fourd_set_error(cnx, -1, "cannot encode password");
        return FOURD_ERROR;
    }

    fourd_buf_init(&request);
    if (fourd_buf_appendf(
            &request,
            "%03u LOGIN\r\n"
            "USER-NAME-BASE64:%s\r\n"
            "USER-PASSWORD-BASE64:%s\r\n"
            "PREFERRED-IMAGE-TYPES:%s\r\n"
            "REPLY-WITH-BASE64-TEXT:Y\r\n"
            "PROTOCOL-VERSION:%s\r\n"
            "\r\n",
            fourd_next_command_id(cnx), user_b64, password_b64, image_type,
            fourd_protocol_version(cnx)) != 0) {
        free(user_b64);
        free(password_b64);
        fourd_buf_free(&request);
        fourd_set_error(cnx, -1, "out of memory");
        return FOURD_ERROR;
    }
    free(user_b64);
    free(password_b64);

    /* Whatever accepted the connection may not be a 4D SQL server. */
    fourd_socket_set_timeouts(
        cnx, fourd_internal(cnx)->options.connect_timeout_ms != 0
                 ? fourd_internal(cnx)->options.connect_timeout_ms
                 : FOURD_DEFAULT_CONNECT_TIMEOUT_MS);
    if (fourd_io_write(cnx, request.data, request.len) != FOURD_OK) {
        fourd_buf_free(&request);
        return FOURD_ERROR;
    }
    fourd_buf_free(&request);

    memset(&result, 0, sizeof(result));
    result.cnx = cnx;
    status = fourd_protocol_read_header(cnx, &result);
    fourd_result_clear_columns(&result);
    if (status != FOURD_OK)
        return FOURD_ERROR;
    /* A query may take as long as it needs. */
    fourd_socket_set_timeouts(cnx, 0);
    cnx->status = FOURD_OK;
    cnx->error_code = 0;
    cnx->error_string[0] = '\0';
    return FOURD_OK;
}

int fourd_protocol_logout(FOURD *cnx)
{
    FOURD_RESULT result;
    FOURD_BUF request;

    if (cnx == NULL)
        return FOURD_ERROR;
    fourd_buf_init(&request);
    if (fourd_buf_appendf(&request, "%03u LOGOUT\r\n\r\n",
                          fourd_next_command_id(cnx)) != 0) {
        fourd_buf_free(&request);
        return FOURD_ERROR;
    }
    if (fourd_io_write(cnx, request.data, request.len) != FOURD_OK) {
        fourd_buf_free(&request);
        return FOURD_ERROR;
    }
    fourd_buf_free(&request);

    memset(&result, 0, sizeof(result));
    result.cnx = cnx;
    if (fourd_protocol_read_header(cnx, &result) != FOURD_OK) {
        fourd_result_clear_columns(&result);
        return FOURD_ERROR;
    }
    fourd_result_clear_columns(&result);
    return FOURD_OK;
}

int fourd_protocol_query(FOURD *cnx, const char *query, unsigned int nbParam,
                         const FOURD_ELEMENT *param, FOURD_RESULT *result)
{
    FOURD_BUF request;
    char *query_b64;
    unsigned int i;
    unsigned int page;
    int length = 0;
    int excess;
    int status;

    if (cnx == NULL || fourd_internal(cnx) == NULL || query == NULL ||
        result == NULL)
        return FOURD_ERROR;
    query_b64 =
        fourd_b64_encode((const unsigned char *)query, strlen(query), &length);
    if (query_b64 == NULL) {
        fourd_result_set_error(result, -1, "cannot encode query");
        fourd_set_error(cnx, -1, "cannot encode query");
        return FOURD_ERROR;
    }

    page = fourd_internal(cnx) != NULL &&
                   fourd_internal(cnx)->options.fetch_page_size != 0
               ? fourd_internal(cnx)->options.fetch_page_size
               : FOURD_DEFAULT_FETCH_PAGE_SIZE;

    fourd_buf_init(&request);
    if (fourd_buf_appendf(&request,
                          "%03u EXECUTE-STATEMENT\r\n"
                          "STATEMENT-BASE64:%s\r\n"
                          "Output-Mode:release\r\n"
                          "FIRST-PAGE-SIZE:%u\r\n",
                          fourd_next_command_id(cnx), query_b64, page) != 0) {
        free(query_b64);
        fourd_buf_free(&request);
        fourd_result_set_error(result, -1, "out of memory");
        fourd_set_error(cnx, -1, "out of memory");
        return FOURD_ERROR;
    }
    free(query_b64);

    if (nbParam > 0) {
        if (fourd_buf_append_str(&request, "PARAMETER-TYPES:") != 0) {
            fourd_buf_free(&request);
            fourd_result_set_error(result, -1, "out of memory");
            return FOURD_ERROR;
        }
        for (i = 0; i < nbParam; i++) {
            if (param[i].type == VK_UNKNOW ||
                fourd_buf_appendf(
                    &request, " %s",
                    param[i].type == VK_TIMESTAMP
                        ? "VK_TIME"
                        : stringFromType(param[i].type)) != 0) {
                fourd_buf_free(&request);
                fourd_result_set_error(result, -1,
                                       "invalid parameter type");
                fourd_set_error(cnx, -1, "invalid parameter type");
                return FOURD_ERROR;
            }
        }
        if (fourd_buf_append_str(&request, "\r\n") != 0) {
            fourd_buf_free(&request);
            fourd_result_set_error(result, -1, "out of memory");
            return FOURD_ERROR;
        }
    }
    if (fourd_buf_append_str(&request, "\r\n") != 0) {
        fourd_buf_free(&request);
        fourd_result_set_error(result, -1, "out of memory");
        return FOURD_ERROR;
    }

    for (i = 0; i < nbParam; i++) {
        char null = param[i].null ? '0' : '1';

        if (fourd_buf_append_char(&request, null) != 0) {
            fourd_buf_free(&request);
            fourd_result_set_error(result, -1, "out of memory");
            return FOURD_ERROR;
        }
        if (null == '1' &&
            fourd_serialize_value(&request, param[i].type,
                                  param[i].pValue) != 0) {
            fourd_buf_free(&request);
            fourd_result_set_error(result, -1,
                                   "cannot serialize parameter");
            fourd_set_error(cnx, -1, "cannot serialize parameter");
            return FOURD_ERROR;
        }
    }

    if (fourd_io_write(cnx, request.data, request.len) != FOURD_OK) {
        fourd_buf_free(&request);
        fourd_result_set_error(result, cnx->error_code, cnx->error_string);
        return FOURD_ERROR;
    }
    fourd_buf_free(&request);

    if (fourd_protocol_read_header(cnx, result) != FOURD_OK) {
        /* These refuse the request before its parameters are read; the server
         * takes them for the next request. */
        if (nbParam > 0 && result->error_code >= 3000 &&
            result->error_code <= 3014)
            fourd_internal(cnx)->out_of_step = 1;
        return FOURD_ERROR;
    }

    fourd_internal(cnx)->out_of_step = 1;
    result->cnx = cnx;
    result->first_row = 0;
    result->numRow = -1;

    switch (result->resultType) {
    case UPDATE_COUNT:
        result->elmt = NULL;
        cnx->updated_row = 0;
        status = fourd_parse_update_count(cnx, result);
        break;
    case RESULT_SET:
        cnx->updated_row = -1;
        /* After several statements, the number of rows sent is that of the
         * first one.  If the last one has fewer, an end marker follows. */
        excess = fourd_internal(cnx)->command_count > 1 &&
                 result->row_count_sent > result->row_count;
        if (excess)
            result->row_count_sent = result->row_count;
        status = fourd_parse_rows(cnx, result, &result->row_type);
        if (status == FOURD_OK && excess) {
            unsigned char marker[5];

            status = fourd_io_read_exact(cnx, marker, sizeof(marker));
            if (status != FOURD_OK) {
                fourd_result_set_error(result, cnx->error_code,
                                       cnx->error_string);
            } else if (marker[0] != FOURD_STATUS_ABORTED) {
                fourd_result_set_error(result, -1,
                                       "unexpected data after the last row");
                status = FOURD_ERROR;
            }
        }
        break;
    default:
        fourd_result_set_error(result, -1,
                               "unsupported result type in response");
        fourd_set_error(cnx, -1, "unsupported result type in response");
        return FOURD_ERROR;
    }
    if (status == FOURD_OK)
        fourd_internal(cnx)->out_of_step = 0;
    return status;
}

int fourd_protocol_fetch(FOURD *cnx, FOURD_RESULT *result, unsigned int first,
                         unsigned int last)
{
    FOURD_RESULT tmp;
    FOURD_BUF request;
    FOURD_ROW_TYPE old_row_type;
    FOURD_ELEMENT *old_elmt;
    unsigned int old_sent;
    const FOURD_ROW_TYPE *row_type;
    int status;

    if (cnx == NULL || result == NULL || last < first)
        return FOURD_ERROR;

    fourd_buf_init(&request);
    if (fourd_buf_appendf(&request,
                          "%03u FETCH-RESULT\r\n"
                          "STATEMENT-ID:%d\r\n"
                          "COMMAND-INDEX:%03d\r\n"
                          "FIRST-ROW-INDEX:%u\r\n"
                          "LAST-ROW-INDEX:%u\r\n"
                          "OUTPUT-MODE:RELEASE\r\n"
                          "\r\n",
                          fourd_next_command_id(cnx), result->id_statement,
                          result->id_commande, first, last) != 0) {
        fourd_buf_free(&request);
        return FOURD_ERROR;
    }
    if (fourd_io_write(cnx, request.data, request.len) != FOURD_OK) {
        fourd_buf_free(&request);
        fourd_result_set_error(result, cnx->error_code, cnx->error_string);
        return FOURD_ERROR;
    }
    fourd_buf_free(&request);

    memset(&tmp, 0, sizeof(tmp));
    tmp.cnx = cnx;
    tmp.updateability = result->updateability;
    tmp.row_count = result->row_count;
    tmp.first_row = first;
    tmp.row_count_sent = last - first + 1;

    status = fourd_protocol_read_header(cnx, &tmp);
    if (status != FOURD_OK) {
        fourd_result_set_error(result, tmp.error_code, tmp.error_string);
        fourd_result_clear_columns(&tmp);
        fourd_free_element_array(&tmp.row_type, tmp.elmt, tmp.row_count_sent);
        return FOURD_ERROR;
    }

    fourd_internal(cnx)->out_of_step = 1;
    row_type = tmp.row_type.nbColumn > 0 ? &tmp.row_type : &result->row_type;
    if (fourd_parse_rows(cnx, &tmp, row_type) != FOURD_OK) {
        fourd_result_set_error(result, tmp.error_code, tmp.error_string);
        fourd_result_clear_columns(&tmp);
        fourd_free_element_array(&tmp.row_type, tmp.elmt, tmp.row_count_sent);
        return FOURD_ERROR;
    }

    fourd_internal(cnx)->out_of_step = 0;
    old_elmt = result->elmt;
    old_sent = result->row_count_sent;
    old_row_type = result->row_type;

    if (tmp.row_type.nbColumn > 0) {
        fourd_result_clear_columns(result);
        result->row_type = tmp.row_type;
        tmp.row_type.Column = NULL;
        tmp.row_type.nbColumn = 0;
    }

    result->elmt = tmp.elmt;
    tmp.elmt = NULL;
    result->row_count_sent = tmp.row_count_sent;
    result->first_row = first;
    result->updateability = tmp.updateability;
    result->status = FOURD_OK;
    result->error_code = 0;
    result->error_string[0] = '\0';

    fourd_free_element_array(&old_row_type, old_elmt, old_sent);
    fourd_result_clear_columns(&tmp);
    return FOURD_OK;
}

int fourd_protocol_close_statement(FOURD *cnx, int statement_id)
{
    FOURD_RESULT result;
    FOURD_BUF request;
    int status;

    if (cnx == NULL)
        return FOURD_ERROR;
    fourd_buf_init(&request);
    if (fourd_buf_appendf(&request,
                          "%03u CLOSE-STATEMENT\r\n"
                          "STATEMENT-ID:%d\r\n\r\n",
                          fourd_next_command_id(cnx), statement_id) != 0) {
        fourd_buf_free(&request);
        return FOURD_ERROR;
    }
    if (fourd_io_write(cnx, request.data, request.len) != FOURD_OK) {
        fourd_buf_free(&request);
        return FOURD_ERROR;
    }
    fourd_buf_free(&request);

    memset(&result, 0, sizeof(result));
    result.cnx = cnx;
    status = fourd_protocol_read_header(cnx, &result);
    fourd_result_clear_columns(&result);
    return status == FOURD_OK ? FOURD_OK : FOURD_ERROR;
}

void fourd_release_statement(FOURD *cnx, int statement_id)
{
    FOURD_INTERNAL *impl = fourd_internal(cnx);
    FOURD_LONG8 error_code;
    int status;
    char error_string[ERROR_STRING_LENGTH];

    if (impl == NULL || statement_id == 0 || !cnx->connected ||
        impl->out_of_step || fourd_socket_peer_is_gone(cnx))
        return;
    error_code = cnx->error_code;
    status = cnx->status;
    memcpy(error_string, cnx->error_string, sizeof(error_string));
    (void)fourd_protocol_close_statement(cnx, statement_id);
    cnx->error_code = error_code;
    cnx->status = status;
    memcpy(cnx->error_string, error_string, sizeof(error_string));
}
