/*
 * Internal declarations for lib4d_sql.  This header is not installed.
 */
#ifndef FOURD_INT_H
#define FOURD_INT_H

#include "fourd.h"

#include <stdarg.h>
#include <stddef.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

/* ------------------------------------------------------------------ */
/* Growable byte/string buffer                                        */
/* ------------------------------------------------------------------ */
typedef struct {
    char *data;
    size_t len;
    size_t cap;
} FOURD_BUF;

void fourd_buf_init(FOURD_BUF *buf);
void fourd_buf_free(FOURD_BUF *buf);
void fourd_buf_reset(FOURD_BUF *buf);
int fourd_buf_append(FOURD_BUF *buf, const void *data, size_t len);
int fourd_buf_append_str(FOURD_BUF *buf, const char *text);
int fourd_buf_append_char(FOURD_BUF *buf, char c);
int fourd_buf_appendf(FOURD_BUF *buf, const char *format, ...)
#if defined(__GNUC__)
    __attribute__((format(printf, 2, 3)))
#endif
    ;

/* Returns a NUL-terminated string or NULL.  Caller frees. */
char *fourd_buf_detach_string(FOURD_BUF *buf);

/* ------------------------------------------------------------------ */
/* Connection state                                                   */
/* ------------------------------------------------------------------ */
#define FOURD_RX_BUFFER_SIZE 65536

/* A result handed out to the caller.  The connection keeps a list of them so
 * that a result can be freed after its connection. */
typedef struct FOURD_LIVE_RESULT {
    FOURD_RESULT result; /* must be first */
    struct FOURD_LIVE_RESULT *next;
} FOURD_LIVE_RESULT;

typedef struct FOURD_INTERNAL {
    char *host;
    char *tls_hostname;
    unsigned int port;
    FOURD_OPTIONS options;
    char protocol_version[64];

    unsigned char *rx;
    size_t rx_len;
    size_t rx_pos;

    void *tls; /* SSL* */
    void *tls_ctx; /* SSL_CTX* */

    int last_socket_error;

    unsigned int command_id;

    /* copies of the caller's strings that `options` points to */
    char *tls_ca_file;
    char *tls_cert_file;
    char *tls_key_file;

    FOURD_LIVE_RESULT *results;

    /* number of statements the last reply answers */
    unsigned int command_count;

    /* non-zero while the next byte from the server is not known to be the
     * start of a reply: nothing may be sent on the library's own initiative */
    int out_of_step;
} FOURD_INTERNAL;

FOURD_INTERNAL *fourd_internal(FOURD *cnx);
const char *fourd_protocol_version(FOURD *cnx);
unsigned int fourd_next_command_id(FOURD *cnx);

/* ------------------------------------------------------------------ */
/* Errors                                                             */
/* ------------------------------------------------------------------ */
void fourd_set_error(FOURD *cnx, FOURD_LONG8 code, const char *message);
void fourd_set_errorf(FOURD *cnx, FOURD_LONG8 code, const char *format, ...)
#if defined(__GNUC__)
    __attribute__((format(printf, 3, 4)))
#endif
    ;
void fourd_result_set_error(FOURD_RESULT *res, FOURD_LONG8 code,
                            const char *message);
void fourd_result_set_errorf(FOURD_RESULT *res, FOURD_LONG8 code,
                             const char *format, ...)
#if defined(__GNUC__)
    __attribute__((format(printf, 3, 4)))
#endif
    ;

/* ------------------------------------------------------------------ */
/* communication.c                                                    */
/* ------------------------------------------------------------------ */
int fourd_socket_connect(FOURD *cnx, const char *host, unsigned int port,
                         unsigned int timeout_ms);
void fourd_socket_disconnect(FOURD *cnx);
/* Limits each read and write; 0 waits for as long as it takes. */
int fourd_socket_set_timeouts(FOURD *cnx, unsigned int milliseconds);
/* Non-zero if writing is known to be pointless; on Unix it could also raise
 * SIGPIPE. */
int fourd_socket_peer_is_gone(FOURD *cnx);
int fourd_tls_start(FOURD *cnx, FOURD_TLS_MODE mode);
void fourd_tls_stop(FOURD *cnx);
int fourd_io_write(FOURD *cnx, const void *data, size_t len);
int fourd_io_read_exact(FOURD *cnx, void *data, size_t len);
int fourd_io_read_line(FOURD *cnx, FOURD_BUF *line);

/* ------------------------------------------------------------------ */
/* fourd_interne.c                                                    */
/* ------------------------------------------------------------------ */
int fourd_protocol_login(FOURD *cnx, const char *user, const char *password,
                         const char *image_type);
int fourd_protocol_logout(FOURD *cnx);
int fourd_protocol_query(FOURD *cnx, const char *query, unsigned int nbParam,
                         const FOURD_ELEMENT *param, FOURD_RESULT *result);
int fourd_protocol_fetch(FOURD *cnx, FOURD_RESULT *result, unsigned int first,
                         unsigned int last);
int fourd_protocol_close_statement(FOURD *cnx, int statement_id);

/* Close a statement as part of the library's own cleanup, if there is one and
 * the connection can still carry the request.  Keeps the last error. */
void fourd_release_statement(FOURD *cnx, int statement_id);

/* Read and validate a response header.  Fills result->row_type when the
 * response describes columns; keeps the existing columns for FETCH. */
int fourd_protocol_read_header(FOURD *cnx, FOURD_RESULT *result);

int fourd_get_header(const char *headers, const char *name, char *value,
                     size_t value_size);

/* ------------------------------------------------------------------ */
/* Result memory management                                           */
/* ------------------------------------------------------------------ */
void fourd_result_clear_data(FOURD_RESULT *res);
void fourd_result_clear_columns(FOURD_RESULT *res);
void *fourd_copy_value(FOURD_TYPE type, const void *value);
void fourd_free_value(FOURD_TYPE type, void *value);
int fourd_serialize_value(FOURD_BUF *buf, FOURD_TYPE type, const void *value);

/* ------------------------------------------------------------------ */
/* Portability helpers (utils.c)                                      */
/* ------------------------------------------------------------------ */
int fourd_ascii_casecmp(const char *a, const char *b);
int fourd_utf16le_to_utf8(const unsigned char *src, size_t units, char **out,
                          int *out_len);
int fourd_utf8_to_utf16le(const unsigned char *src, size_t len,
                          unsigned char **out, int *units);
void fourd_sleep_ms(unsigned int milliseconds);

#endif /* FOURD_INT_H */
