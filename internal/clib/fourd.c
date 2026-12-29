/*
 * Public API for the 4D SQL client library.
 */
#include "fourd_int.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#ifndef WIN32
#include <limits.h>
#endif

static char *fourd_strdup_local(const char *s)
{
    size_t length;
    char *copy;

    if (s == NULL)
        return NULL;
    length = strlen(s);
    copy = (char *)malloc(length + 1);
    if (copy == NULL)
        return NULL;
    memcpy(copy, s, length + 1);
    return copy;
}

/* Replace an owned string with a copy of `value`, which may be NULL. */
static int fourd_replace_string(char **slot, const char *value)
{
    char *copy = fourd_strdup_local(value);

    if (value != NULL && copy == NULL)
        return 1;
    free(*slot);
    *slot = copy;
    return 0;
}

const char *fourd_library_version(void)
{
    return FOURD_VERSION_STRING;
}

void fourd_options_init(FOURD_OPTIONS *options)
{
    if (options == NULL)
        return;
    memset(options, 0, sizeof(*options));
    options->connect_timeout_ms = FOURD_DEFAULT_CONNECT_TIMEOUT_MS;
    options->fetch_page_size = FOURD_DEFAULT_FETCH_PAGE_SIZE;
    options->tls_mode = FOURD_TLS_DISABLED;
    options->protocol_version = "13.0";
}

FOURD *fourd_init(void)
{
    FOURD *cnx;
    FOURD_INTERNAL *impl;

#ifdef WIN32
    WSADATA wsaData;

    if (WSAStartup(MAKEWORD(2, 2), &wsaData) != 0)
        return NULL;
#endif
    cnx = (FOURD *)calloc(1, sizeof(*cnx));
    if (cnx == NULL) {
#ifdef WIN32
        WSACleanup();
#endif
        return NULL;
    }
    impl = (FOURD_INTERNAL *)calloc(1, sizeof(*impl));
    if (impl == NULL) {
        free(cnx);
#ifdef WIN32
        WSACleanup();
#endif
        return NULL;
    }
    impl->rx = (unsigned char *)malloc(FOURD_RX_BUFFER_SIZE);
    if (impl->rx == NULL) {
        free(impl);
        free(cnx);
#ifdef WIN32
        WSACleanup();
#endif
        return NULL;
    }
#ifdef WIN32
    cnx->wsaData = wsaData;
#endif
    cnx->socket = INVALID_SOCKET;
    cnx->init = 1;
    cnx->connected = 0;
    cnx->updated_row = -1;
    cnx->internal = impl;
    fourd_options_init(&impl->options);
    return cnx;
}

int fourd_connect(FOURD *cnx, const char *host, const char *user,
                  const char *password, const char *base, unsigned int port)
{
    FOURD_OPTIONS options;

    fourd_options_init(&options);
    return fourd_connect_ex(cnx, host, user, password, base, port, &options);
}

int fourd_connect_ex(FOURD *cnx, const char *host, const char *user,
                     const char *password, const char *base,
                     unsigned int port, const FOURD_OPTIONS *options)
{
    FOURD_INTERNAL *impl;
    FOURD_OPTIONS defaults;
    const char *tls_hostname;
    int status;

    if (cnx == NULL || !cnx->init || cnx->internal == NULL) {
        if (cnx != NULL)
            fourd_set_error(cnx, -1, "connection is not initialized");
        return FOURD_ERROR;
    }
    if (host == NULL || host[0] == '\0') {
        fourd_set_error(cnx, -1, "host name is required");
        return FOURD_ERROR;
    }
    if (cnx->connected) {
        fourd_set_error(cnx, -1, "connection is already open");
        return FOURD_ERROR;
    }
    impl = (FOURD_INTERNAL *)cnx->internal;

    fourd_options_init(&defaults);
    impl->options = options != NULL ? *options : defaults;
    if (impl->options.connect_timeout_ms == 0)
        impl->options.connect_timeout_ms = FOURD_DEFAULT_CONNECT_TIMEOUT_MS;
    if (impl->options.fetch_page_size == 0)
        impl->options.fetch_page_size = FOURD_DEFAULT_FETCH_PAGE_SIZE;
    if (impl->options.protocol_version == NULL)
        impl->options.protocol_version = "13.0";
    snprintf(impl->protocol_version, sizeof(impl->protocol_version), "%s",
             impl->options.protocol_version);
    impl->options.protocol_version = impl->protocol_version;
    if (port == 0)
        port = FOURD_DEFAULT_PORT;

    tls_hostname = impl->options.tls_hostname;
    if (tls_hostname != NULL && tls_hostname[0] == '\0')
        tls_hostname = NULL;
    status = fourd_replace_string(&impl->host, host) ||
             fourd_replace_string(&impl->tls_hostname, tls_hostname) ||
             fourd_replace_string(&impl->tls_ca_file,
                                  impl->options.tls_ca_file) ||
             fourd_replace_string(&impl->tls_cert_file,
                                  impl->options.tls_cert_file) ||
             fourd_replace_string(&impl->tls_key_file,
                                  impl->options.tls_key_file);
    /* The caller's strings are only borrowed for the duration of this call. */
    impl->options.tls_hostname = impl->tls_hostname;
    impl->options.tls_ca_file = impl->tls_ca_file;
    impl->options.tls_cert_file = impl->tls_cert_file;
    impl->options.tls_key_file = impl->tls_key_file;
    if (status != 0) {
        fourd_set_error(cnx, -1, "out of memory");
        return FOURD_ERROR;
    }
    impl->port = port;
    impl->command_id = 0;
    fourd_set_error(cnx, 0, "");
    cnx->updated_row = -1;

    status = fourd_socket_connect(cnx, host, port,
                                  impl->options.connect_timeout_ms);
    if (status != FOURD_OK) {
        fourd_socket_disconnect(cnx);
        return FOURD_ERROR;
    }

    if (impl->options.tls_mode != FOURD_TLS_DISABLED) {
        status = fourd_tls_start(cnx, impl->options.tls_mode);
        if (status != FOURD_OK) {
            if (impl->options.tls_mode == FOURD_TLS_PREFERRED) {
                /* Retry without TLS.  The server must be a plain-text one. */
                fourd_socket_disconnect(cnx);
                status = fourd_socket_connect(
                    cnx, host, port, impl->options.connect_timeout_ms);
                if (status != FOURD_OK) {
                    fourd_socket_disconnect(cnx);
                    return FOURD_ERROR;
                }
                cnx->tls_active = 0;
                fourd_set_error(cnx, 0, "");
            } else {
                fourd_socket_disconnect(cnx);
                return FOURD_ERROR;
            }
        }
    }

    status = fourd_protocol_login(cnx, user, password, NULL);
    if (status != FOURD_OK) {
        fourd_socket_disconnect(cnx);
        return FOURD_ERROR;
    }
    return FOURD_OK;
}

int fourd_close(FOURD *cnx)
{
    FOURD_INTERNAL *impl;
    int status = FOURD_OK;

    if (cnx == NULL || !cnx->init)
        return FOURD_ERROR;
    impl = (FOURD_INTERNAL *)cnx->internal;

    if (cnx->connected) {
        if (fourd_protocol_logout(cnx) != FOURD_OK)
            status = FOURD_ERROR;
        fourd_socket_disconnect(cnx);
    }
    if (impl != NULL) {
        impl->command_id = 0;
    }
    memset(cnx->error_string, 0, sizeof(cnx->error_string));
    cnx->error_code = 0;
    cnx->status = FOURD_OK;
    cnx->updated_row = -1;
    return status;
}

void fourd_free(FOURD *cnx)
{
    FOURD_INTERNAL *impl;

    if (cnx == NULL)
        return;
    if (cnx->init) {
        (void)fourd_close(cnx);
        impl = (FOURD_INTERNAL *)cnx->internal;
        if (impl != NULL) {
            FOURD_LIVE_RESULT *live;

            /* The caller may still read and free these. */
            for (live = impl->results; live != NULL; live = live->next)
                live->result.cnx = NULL;
            free(impl->host);
            free(impl->tls_hostname);
            free(impl->tls_ca_file);
            free(impl->tls_cert_file);
            free(impl->tls_key_file);
            free(impl->rx);
            free(impl);
            cnx->internal = NULL;
        }
    }
    free(cnx);
#ifdef WIN32
    WSACleanup();
#endif
}

int fourd_exec(FOURD *cnx, const char *query)
{
    FOURD_RESULT result;
    int status;

    if (cnx == NULL || !cnx->connected || query == NULL) {
        if (cnx != NULL)
            fourd_set_error(cnx, -1, "not connected or empty query");
        return FOURD_ERROR;
    }
    memset(&result, 0, sizeof(result));
    status = fourd_protocol_query(cnx, query, 0, NULL, &result);
    if (status != FOURD_OK)
        fourd_set_error(cnx, result.error_code, result.error_string);
    fourd_release_statement(cnx, result.id_statement);
    fourd_result_clear_data(&result);
    fourd_result_clear_columns(&result);
    return status;
}

FOURD_LONG8 fourd_affected_rows(FOURD *cnx)
{
    if (cnx == NULL)
        return -1;
    return cnx->updated_row;
}

int fourd_errno(FOURD *cnx)
{
    if (cnx == NULL)
        return -1;
    if (cnx->error_code < INT_MIN || cnx->error_code > INT_MAX)
        return -1;
    return (int)cnx->error_code;
}

FOURD_LONG8 fourd_errno64(FOURD *cnx)
{
    return cnx == NULL ? -1 : cnx->error_code;
}

const char *fourd_error(FOURD *cnx)
{
    return cnx == NULL ? "" : cnx->error_string;
}

int fourd_is_tls_active(FOURD *cnx)
{
    return cnx == NULL ? 0 : cnx->tls_active;
}

/* ------------------------------------------------------------------ */
/* Results                                                            */
/* ------------------------------------------------------------------ */
static FOURD_ELEMENT *fourd_current_element(FOURD_RESULT *res,
                                            unsigned int numCol)
{
    unsigned int local_row;

    if (res == NULL || res->elmt == NULL)
        return NULL;
    if (res->numRow < 0 || res->numRow < (int)res->first_row ||
        res->numRow >= (int)(res->first_row + res->row_count_sent))
        return NULL;
    if (numCol >= res->row_type.nbColumn)
        return NULL;
    local_row = (unsigned int)(res->numRow - (int)res->first_row);
    return &res->elmt[(size_t)local_row * res->row_type.nbColumn + numCol];
}

static FOURD_RESULT *fourd_result_new(FOURD *cnx)
{
    FOURD_INTERNAL *impl = fourd_internal(cnx);
    FOURD_LIVE_RESULT *live;

    live = (FOURD_LIVE_RESULT *)calloc(1, sizeof(*live));
    if (live == NULL)
        return NULL;
    live->result.cnx = cnx;
    live->result.numRow = -1;
    live->next = impl->results;
    impl->results = live;
    return &live->result;
}

FOURD_RESULT *fourd_query(FOURD *cnx, const char *query)
{
    FOURD_RESULT *result;

    if (cnx == NULL || !cnx->connected || query == NULL) {
        if (cnx != NULL)
            fourd_set_error(cnx, -1, "not connected or empty query");
        return NULL;
    }
    result = fourd_result_new(cnx);
    if (result == NULL) {
        fourd_set_error(cnx, -1, "out of memory");
        return NULL;
    }
    if (fourd_protocol_query(cnx, query, 0, NULL, result) != FOURD_OK) {
        fourd_set_error(cnx, result->error_code, result->error_string);
        fourd_free_result(result);
        return NULL;
    }
    return result;
}

int fourd_close_statement(FOURD_RESULT *res)
{
    int status;

    if (res == NULL || res->cnx == NULL)
        return FOURD_ERROR;
    if (res->id_statement == 0)
        return FOURD_OK; /* already closed */
    status = fourd_protocol_close_statement(res->cnx, res->id_statement);
    if (status == FOURD_OK || res->cnx->error_code == 3005) /* unknown ID */
        res->id_statement = 0;
    return status;
}

void fourd_free_result(FOURD_RESULT *res)
{
    FOURD_INTERNAL *impl;
    FOURD_LIVE_RESULT **link;

    if (res == NULL)
        return;
    impl = fourd_internal(res->cnx); /* NULL once the connection is freed */
    if (impl != NULL) {
        for (link = &impl->results; *link != NULL; link = &(*link)->next) {
            if (&(*link)->result == res) {
                *link = (*link)->next;
                fourd_release_statement(res->cnx, res->id_statement);
                break;
            }
        }
    }
    fourd_result_clear_data(res);
    fourd_result_clear_columns(res);
    res->header[0] = '\0';
    res->header_size = 0;
    free(res);
}

FOURD_LONG8 fourd_num_rows(FOURD_RESULT *result)
{
    return result == NULL ? 0 : (FOURD_LONG8)result->row_count;
}

int fourd_next_row(FOURD_RESULT *res)
{
    unsigned int next;
    FOURD_INTERNAL *impl;

    if (res == NULL)
        return -1;
    next = (unsigned int)(res->numRow + 1);
    if (next >= res->row_count)
        return 0;

    if (res->elmt == NULL ||
        next >= res->first_row + res->row_count_sent) {
        unsigned int first = next;
        unsigned int last;
        unsigned int page = FOURD_DEFAULT_FETCH_PAGE_SIZE;

        if (res->cnx == NULL)
            return -1; /* the connection was freed */
        impl = (FOURD_INTERNAL *)res->cnx->internal;
        if (impl != NULL && impl->options.fetch_page_size != 0)
            page = impl->options.fetch_page_size;
        if (page == 0)
            page = FOURD_DEFAULT_FETCH_PAGE_SIZE;
        if (first > res->row_count - 1)
            return 0;
        last = first + page - 1;
        if (last < first || last >= res->row_count)
            last = res->row_count - 1;
        if (fourd_protocol_fetch(res->cnx, res, first, last) != FOURD_OK) {
            fourd_set_error(res->cnx, res->error_code, res->error_string);
            return -1;
        }
    }
    res->numRow = (int)next;
    return 1;
}

int fourd_field_is_null(FOURD_RESULT *res, unsigned int numCol)
{
    FOURD_ELEMENT *element = fourd_current_element(res, numCol);

    if (element == NULL)
        return 1;
    return element->null != 0;
}

void *fourd_field(FOURD_RESULT *res, unsigned int numCol)
{
    FOURD_ELEMENT *element = fourd_current_element(res, numCol);

    if (element == NULL || element->null != 0)
        return NULL;
    return element->pValue;
}

FOURD_LONG *fourd_field_long(FOURD_RESULT *res, unsigned int numCol)
{
    FOURD_ELEMENT *element = fourd_current_element(res, numCol);

    if (element == NULL || element->null != 0)
        return NULL;
    switch (element->type) {
    case VK_LONG:
        return (FOURD_LONG *)element->pValue;
    case VK_BOOLEAN:
        res->long_value = (FOURD_LONG)(*(FOURD_BOOLEAN *)element->pValue);
        return &res->long_value;
    case VK_BYTE:
        res->long_value = (FOURD_LONG)(*(FOURD_BYTE *)element->pValue);
        return &res->long_value;
    case VK_WORD:
        res->long_value = (FOURD_LONG)(*(FOURD_WORD *)element->pValue);
        return &res->long_value;
    default:
        return NULL;
    }
}

FOURD_LONG8 *fourd_field_long8(FOURD_RESULT *res, unsigned int numCol)
{
    FOURD_ELEMENT *element = fourd_current_element(res, numCol);

    if (element == NULL || element->null != 0)
        return NULL;
    switch (element->type) {
    case VK_LONG8:
        return (FOURD_LONG8 *)element->pValue;
    case VK_LONG:
        res->long8_value = (FOURD_LONG8)(*(FOURD_LONG *)element->pValue);
        return &res->long8_value;
    case VK_BOOLEAN:
        res->long8_value = (FOURD_LONG8)(*(FOURD_BOOLEAN *)element->pValue);
        return &res->long8_value;
    case VK_BYTE:
        res->long8_value = (FOURD_LONG8)(*(FOURD_BYTE *)element->pValue);
        return &res->long8_value;
    case VK_WORD:
        res->long8_value = (FOURD_LONG8)(*(FOURD_WORD *)element->pValue);
        return &res->long8_value;
    default:
        return NULL;
    }
}

FOURD_REAL *fourd_field_real(FOURD_RESULT *res, unsigned int numCol)
{
    FOURD_ELEMENT *element = fourd_current_element(res, numCol);

    if (element == NULL || element->null != 0 || element->type != VK_REAL)
        return NULL;
    return (FOURD_REAL *)element->pValue;
}

FOURD_BOOLEAN *fourd_field_boolean(FOURD_RESULT *res, unsigned int numCol)
{
    FOURD_ELEMENT *element = fourd_current_element(res, numCol);

    if (element == NULL || element->null != 0 ||
        element->type != VK_BOOLEAN)
        return NULL;
    return (FOURD_BOOLEAN *)element->pValue;
}

FOURD_DURATION *fourd_field_duration(FOURD_RESULT *res, unsigned int numCol)
{
    FOURD_ELEMENT *element = fourd_current_element(res, numCol);

    if (element == NULL || element->null != 0 ||
        element->type != VK_DURATION)
        return NULL;
    return (FOURD_DURATION *)element->pValue;
}

FOURD_TIMESTAMP *fourd_field_timestamp(FOURD_RESULT *res, unsigned int numCol)
{
    FOURD_ELEMENT *element = fourd_current_element(res, numCol);

    if (element == NULL || element->null != 0)
        return NULL;
    if (element->type != VK_TIME && element->type != VK_TIMESTAMP)
        return NULL;
    return (FOURD_TIMESTAMP *)element->pValue;
}

FOURD_STRING *fourd_field_string(FOURD_RESULT *res, unsigned int numCol)
{
    FOURD_ELEMENT *element = fourd_current_element(res, numCol);

    if (element == NULL || element->null != 0)
        return NULL;
    if (element->type != VK_STRING && element->type != VK_TEXT)
        return NULL;
    return (FOURD_STRING *)element->pValue;
}

FOURD_BLOB *fourd_field_blob(FOURD_RESULT *res, unsigned int numCol)
{
    FOURD_ELEMENT *element = fourd_current_element(res, numCol);

    if (element == NULL || element->null != 0)
        return NULL;
    if (element->type != VK_BLOB && element->type != VK_IMAGE &&
        element->type != VK_BLOB_OBJ)
        return NULL;
    return (FOURD_BLOB *)element->pValue;
}

static int fourd_format_timestamp(const FOURD_TIMESTAMP *ts, char *buffer,
                                  size_t size)
{
    unsigned int hour;
    unsigned int minute;
    unsigned int second;
    unsigned int milli = ts->milli;

    hour = milli / (60u * 60u * 1000u);
    milli -= hour * 60u * 60u * 1000u;
    minute = milli / (60u * 1000u);
    milli -= minute * 60u * 1000u;
    second = milli / 1000u;
    milli -= second * 1000u;
    return snprintf(buffer, size, "%04d/%02d/%02d %02d:%02d:%02d.%03u",
                    (int)ts->year, (int)ts->mounth, (int)ts->day, hour,
                    minute, second, milli);
}

static int fourd_format_value(FOURD_ELEMENT *element, int utf8, char **value,
                              int *len)
{
    char buffer[256];

    *value = NULL;
    *len = 0;
    if (element == NULL || element->null != 0)
        return 0;

    switch (element->type) {
    case VK_BOOLEAN:
        snprintf(buffer, sizeof(buffer), "%d",
                 *(FOURD_BOOLEAN *)element->pValue != 0 ? 1 : 0);
        break;
    case VK_BYTE:
        snprintf(buffer, sizeof(buffer), "%d",
                 (int)*(FOURD_BYTE *)element->pValue);
        break;
    case VK_WORD:
        snprintf(buffer, sizeof(buffer), "%d",
                 (int)*(FOURD_WORD *)element->pValue);
        break;
    case VK_LONG:
        snprintf(buffer, sizeof(buffer), "%ld",
                 (long)*(FOURD_LONG *)element->pValue);
        break;
    case VK_LONG8:
        snprintf(buffer, sizeof(buffer), "%lld",
                 (long long)*(FOURD_LONG8 *)element->pValue);
        break;
    case VK_DURATION:
        snprintf(buffer, sizeof(buffer), "%lld",
                 (long long)*(FOURD_DURATION *)element->pValue);
        break;
    case VK_REAL:
        snprintf(buffer, sizeof(buffer), "%.15g",
                 *(FOURD_REAL *)element->pValue);
        break;
    case VK_TIME:
    case VK_TIMESTAMP:
        fourd_format_timestamp((FOURD_TIMESTAMP *)element->pValue, buffer,
                               sizeof(buffer));
        break;
    case VK_STRING:
    case VK_TEXT: {
        FOURD_STRING *string = (FOURD_STRING *)element->pValue;

        if (string->length < 0)
            return 0;
        if (!utf8) {
            size_t bytes = (size_t)string->length * 2;
            char *copy = (char *)malloc(bytes + 2);

            if (copy == NULL)
                return 0;
            if (bytes > 0)
                memcpy(copy, string->data, bytes);
            copy[bytes] = '\0';
            copy[bytes + 1] = '\0';
            *value = copy;
            *len = (int)bytes;
            return 1;
        }
        {
            char *utf = NULL;
            int utf_len = 0;

            if (fourd_utf16le_to_utf8(string->data,
                                      (size_t)string->length, &utf,
                                      &utf_len) != 0)
                return 0;
            *value = utf;
            *len = utf_len;
            return 1;
        }
    }
    default:
        /* FLOAT, BLOB, IMAGE and BLOB_OBJ do not have a generic text form. */
        return 0;
    }

    {
        size_t length = strlen(buffer);
        char *copy = (char *)malloc(length + 1);

        if (copy == NULL)
            return 0;
        memcpy(copy, buffer, length + 1);
        *value = copy;
        *len = (int)length;
        return 1;
    }
}

int fourd_field_to_string(FOURD_RESULT *res, unsigned int numCol, char **value,
                          int *len)
{
    FOURD_ELEMENT *element = fourd_current_element(res, numCol);

    if (value == NULL || len == NULL) {
        if (res != NULL && res->cnx != NULL)
            fourd_set_error(res->cnx, -1, "invalid output argument");
        return 0;
    }
    *value = NULL;
    *len = 0;
    if (element == NULL) {
        if (res != NULL && res->cnx != NULL)
            fourd_set_error(res->cnx, -1, "row or column out of range");
        return 0;
    }
    return fourd_format_value(element, 0, value, len);
}

int fourd_field_to_utf8(FOURD_RESULT *res, unsigned int numCol, char **value,
                        int *len)
{
    FOURD_ELEMENT *element = fourd_current_element(res, numCol);

    if (value == NULL || len == NULL) {
        if (res != NULL && res->cnx != NULL)
            fourd_set_error(res->cnx, -1, "invalid output argument");
        return 0;
    }
    *value = NULL;
    *len = 0;
    if (element == NULL) {
        if (res != NULL && res->cnx != NULL)
            fourd_set_error(res->cnx, -1, "row or column out of range");
        return 0;
    }
    return fourd_format_value(element, 1, value, len);
}

const char *fourd_get_column_name(FOURD_RESULT *res, unsigned int numCol)
{
    if (res == NULL || res->row_type.Column == NULL ||
        numCol >= res->row_type.nbColumn)
        return "";
    return res->row_type.Column[numCol].sColumnName;
}

FOURD_TYPE fourd_get_column_type(FOURD_RESULT *res, unsigned int numCol)
{
    if (res == NULL || res->row_type.Column == NULL ||
        numCol >= res->row_type.nbColumn)
        return VK_UNKNOW;
    return res->row_type.Column[numCol].type;
}

int fourd_num_columns(FOURD_RESULT *res)
{
    return res == NULL ? 0 : (int)res->row_type.nbColumn;
}

/* ------------------------------------------------------------------ */
/* Prepared statements                                                */
/* ------------------------------------------------------------------ */
FOURD_STATEMENT *fourd_prepare_statement(FOURD *cnx, const char *query)
{
    FOURD_STATEMENT *state;

    if (cnx == NULL || !cnx->connected || query == NULL)
        return NULL;
    state = (FOURD_STATEMENT *)calloc(1, sizeof(*state));
    if (state == NULL)
        return NULL;
    state->query = fourd_strdup_local(query);
    if (state->query == NULL) {
        free(state);
        return NULL;
    }
    state->cnx = cnx;
    return state;
}

int fourd_bind_param(FOURD_STATEMENT *state, unsigned int numParam,
                     FOURD_TYPE type, void *val)
{
    FOURD_ELEMENT element;
    void *copy = NULL;

    if (state == NULL || type == VK_UNKNOW) {
        if (state != NULL && state->cnx != NULL)
            fourd_set_error(state->cnx, -1, "invalid statement or type");
        return FOURD_ERROR;
    }
    if (type == VK_IMAGE || type == VK_BLOB_OBJ) {
        if (state->cnx != NULL)
            fourd_set_error(state->cnx, -1,
                            "4D SQL server cannot bind IMAGE or object "
                            "parameters; use a BLOB or a SQL expression");
        return FOURD_ERROR;
    }
    if (val != NULL) {
        copy = fourd_copy_value(type, val);
        if (copy == NULL) {
            fourd_set_error(state->cnx, -1, "cannot copy parameter");
            return FOURD_ERROR;
        }
    }

    if (numParam >= state->nbAllocElement) {
        unsigned int capacity = numParam + 1;
        FOURD_ELEMENT *grown;

        if (capacity < 8)
            capacity = 8;
        grown = (FOURD_ELEMENT *)realloc(
            state->elmt, (size_t)capacity * sizeof(FOURD_ELEMENT));
        if (grown == NULL) {
            if (copy != NULL)
                fourd_free_value(type, copy);
            fourd_set_error(state->cnx, -1, "out of memory");
            return FOURD_ERROR;
        }
        memset(grown + state->nbAllocElement, 0,
               (size_t)(capacity - state->nbAllocElement) *
                   sizeof(FOURD_ELEMENT));
        state->elmt = grown;
        state->nbAllocElement = capacity;
    }

    if (state->elmt[numParam].pValue != NULL)
        fourd_free_value(state->elmt[numParam].type,
                         state->elmt[numParam].pValue);
    memset(&element, 0, sizeof(element));
    element.type = type;
    element.null = val == NULL ? 1 : 0;
    element.pValue = copy;
    state->elmt[numParam] = element;
    if (numParam >= state->nb_element)
        state->nb_element = numParam + 1;
    return FOURD_OK;
}

FOURD_RESULT *fourd_exec_statement(FOURD_STATEMENT *state)
{
    FOURD_RESULT *result;

    if (state == NULL || state->cnx == NULL || !state->cnx->connected)
        return NULL;
    result = fourd_result_new(state->cnx);
    if (result == NULL) {
        fourd_set_error(state->cnx, -1, "out of memory");
        return NULL;
    }
    if (fourd_protocol_query(state->cnx, state->query, state->nb_element,
                             state->elmt, result) != FOURD_OK) {
        fourd_set_error(state->cnx, result->error_code,
                        result->error_string);
        fourd_free_result(result);
        return NULL;
    }
    return result;
}

void fourd_free_statement(FOURD_STATEMENT *state)
{
    unsigned int i;

    if (state == NULL)
        return;
    if (state->elmt != NULL) {
        for (i = 0; i < state->nb_element; i++) {
            if (state->elmt[i].pValue != NULL)
                fourd_free_value(state->elmt[i].type, state->elmt[i].pValue);
        }
        free(state->elmt);
    }
    free(state->query);
    free(state);
}
