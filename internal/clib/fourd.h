/*
 * lib4d_sql - client library for the 4D SQL server wire protocol.
 *
 * Copyright (C) 2009 4D SAS
 * Modernised 2026, see LICENSE for the available licences.
 */
#ifndef FOURD_H
#define FOURD_H

#include <stddef.h>
#include <stdint.h>

#ifdef _WIN32
#  ifndef WIN32
#    define WIN32 1
#  endif
#  ifndef WIN32_LEAN_AND_MEAN
#    define WIN32_LEAN_AND_MEAN
#  endif
#  include <winsock2.h>
#  include <ws2tcpip.h>
#else
#  include <sys/types.h>
#  include <sys/socket.h>
#  include <netinet/in.h>
#  include <arpa/inet.h>
#  include <unistd.h>
#  include <errno.h>
#  include <netdb.h>
#  ifndef INVALID_SOCKET
#    define INVALID_SOCKET (-1)
#  endif
#  ifndef SOCKET_ERROR
#    define SOCKET_ERROR (-1)
#  endif
#  ifndef closesocket
#    define closesocket(s) close(s)
#  endif
typedef int SOCKET;
typedef struct sockaddr_in SOCKADDR_IN;
typedef struct sockaddr SOCKADDR;
typedef struct in_addr IN_ADDR;
#endif

#if defined(_WIN32) && defined(FOURD_SHARED)
#  if defined(FOURD_BUILDING_LIBRARY)
#    define FOURD_API __declspec(dllexport)
#  else
#    define FOURD_API __declspec(dllimport)
#  endif
#elif defined(__GNUC__) && defined(FOURD_BUILDING_LIBRARY)
#  define FOURD_API __attribute__((visibility("default")))
#else
#  define FOURD_API
#endif

#ifdef __cplusplus
extern "C" {
#endif

#define FOURD_VERSION_MAJOR 2
#define FOURD_VERSION_MINOR 0
#define FOURD_VERSION_PATCH 2
#define FOURD_VERSION_STRING "2.0.2"

/* Default TCP port of the 4D SQL server.  It is configurable in 4D. */
#define FOURD_DEFAULT_PORT 19812
#define FOURD_DEFAULT_CONNECT_TIMEOUT_MS 15000
#define FOURD_DEFAULT_FETCH_PAGE_SIZE 100

/* Kept for source compatibility with the original header. */
#define VERBOSE 0
#define BUFFER_LENGTH 131072
#define ERROR_STRING_LENGTH 2048
#define MAX_HEADER_SIZE 2048
#define DEFAULT_IMAGE_TYPE "" /* pictures come as they are stored */
#define MAX_LENGTH_COLUMN_NAME 255

#define FOURD_OK 0
#define FOURD_ERROR 1

/*
 * Wire types used by the 4D SQL server.
 *
 * VK_TIME is 4D's Date type and VK_DURATION is 4D's Time type; the names are
 * historical.  VK_BLOB_OBJ carries 4D's internal object encoding and was
 * added to the protocol in 4D 21.  It is exposed as a BLOB; use
 * `CAST([field] AS VARCHAR)` or JSON functions in SQL to read it as text.
 */
typedef enum {
    VK_UNKNOW = 0,
    VK_BOOLEAN,
    VK_BYTE,
    VK_WORD,
    VK_LONG,
    VK_LONG8,
    VK_REAL,
    VK_FLOAT,
    VK_TIME,
    VK_TIMESTAMP,
    VK_DURATION,
    VK_TEXT,
    VK_STRING,
    VK_BLOB,
    VK_IMAGE,
    VK_BLOB_OBJ
} FOURD_TYPE;

#define VK_UNKNOWN VK_UNKNOW
#define VK_OBJECT VK_BLOB_OBJ

FOURD_API FOURD_TYPE typeFromString(const char *type);
FOURD_API const char *stringFromType(FOURD_TYPE type);

/* Return the fixed wire size, -1 for a variable-length type, 0 if unknown. */
FOURD_API int vk_sizeof(FOURD_TYPE type);

typedef enum {
    UNKNOW = 0,
    UPDATE_COUNT,
    RESULT_SET
} FOURD_RESULT_TYPE;

FOURD_API FOURD_RESULT_TYPE resultTypeFromString(const char *type);
FOURD_API const char *stringFromResultType(FOURD_RESULT_TYPE type);

/*
 * Values returned by the field accessors use the following layout.
 *
 * FOURD_STRING contains UTF-16LE code units (the 4D wire representation) and
 * `length` is the number of code units, not bytes.  `data` is always
 * terminated by an extra NUL code unit.
 */
typedef int16_t FOURD_BOOLEAN;
typedef int16_t FOURD_BYTE;
typedef int16_t FOURD_WORD;
typedef int32_t FOURD_LONG;
typedef int64_t FOURD_LONG8;
typedef double FOURD_REAL;
typedef int64_t FOURD_DURATION; /* milliseconds */

typedef struct {
    int32_t exp;
    char sign;
    int32_t data_length;
    void *data;
} FOURD_FLOAT;

typedef struct {
    int16_t year;
    char mounth; /* kept for source compatibility; it is the month */
    char day;
    uint32_t milli;
} FOURD_TIMESTAMP;

typedef struct {
    int32_t length;
    unsigned char *data;
} FOURD_STRING;

typedef struct {
    int32_t length;
    void *data;
} FOURD_BLOB;

typedef FOURD_BLOB FOURD_OBJECT;

/* TLS modes, in the same spirit as libpq's sslmode. */
typedef enum {
    FOURD_TLS_DISABLED = 0, /* plain TCP */
    FOURD_TLS_PREFERRED = 1, /* try TLS, fall back to plain TCP */
    FOURD_TLS_REQUIRED = 2, /* TLS without certificate verification */
    FOURD_TLS_VERIFY_CA = 3, /* verify the certificate chain only */
    FOURD_TLS_VERIFY_FULL = 4 /* verify chain and host name */
} FOURD_TLS_MODE;

typedef struct {
    unsigned int connect_timeout_ms; /* 0 => FOURD_DEFAULT_CONNECT_TIMEOUT_MS */
    unsigned int fetch_page_size; /* 0 => FOURD_DEFAULT_FETCH_PAGE_SIZE */
    FOURD_TLS_MODE tls_mode;
    const char *tls_ca_file; /* PEM bundle; NULL uses system roots */
    const char *tls_hostname; /* optional SNI/verification name; defaults to host */
    const char *tls_cert_file; /* optional client certificate (PEM) */
    const char *tls_key_file; /* private key for tls_cert_file (PEM) */
    const char *protocol_version; /* NULL => "13.0" */
} FOURD_OPTIONS;

typedef struct FOURD {
#ifdef WIN32
    WSADATA wsaData;
    SOCKET socket;
#else
    int socket;
#endif
    int init; /* non-zero after fourd_init() */
    int connected;

    /* last error */
    int status;
    FOURD_LONG8 error_code;
    char error_string[ERROR_STRING_LENGTH];

    /* affected rows of the last INSERT/UPDATE/DELETE, or -1 */
    FOURD_LONG8 updated_row;

    int tls_active;

    /* private implementation state; do not touch */
    void *internal;
} FOURD;

typedef struct {
    FOURD_TYPE type;
    char null; /* 0 = value, 1 = NULL */
    void *pValue;
} FOURD_ELEMENT;

typedef struct {
    char sType[255];
    FOURD_TYPE type;
    char sColumnName[MAX_LENGTH_COLUMN_NAME];
} FOURD_COLUMN;

typedef struct {
    unsigned int nbColumn;
    FOURD_COLUMN *Column;
} FOURD_ROW_TYPE;

typedef struct {
    FOURD *cnx;
    char header[MAX_HEADER_SIZE]; /* truncated copy of the last response header */
    unsigned int header_size;

    int status; /* FOURD_OK or FOURD_ERROR */
    FOURD_LONG8 error_code;
    char error_string[ERROR_STRING_LENGTH];

    FOURD_RESULT_TYPE resultType;

    int id_statement;
    int id_commande;
    int updateability;

    unsigned int row_count; /* total rows in the result set */
    unsigned int row_count_sent; /* rows currently buffered */
    unsigned int first_row; /* absolute index of the first buffered row */

    FOURD_ROW_TYPE row_type;
    FOURD_ELEMENT *elmt;

    int numRow; /* current absolute row index, -1 before the first row */

    /* scratch values used by the convenience integer accessors */
    FOURD_LONG long_value;
    FOURD_LONG8 long8_value;
} FOURD_RESULT;

typedef struct {
    FOURD *cnx;
    char *query; /* owned */
    unsigned int nb_element;
    unsigned int nbAllocElement;
    FOURD_ELEMENT *elmt;
} FOURD_STATEMENT;

FOURD_API const char *fourd_library_version(void);
FOURD_API void fourd_options_init(FOURD_OPTIONS *options);

FOURD_API FOURD *fourd_init(void);
FOURD_API int fourd_connect(FOURD *cnx, const char *host, const char *user,
                            const char *password, const char *base,
                            unsigned int port);
FOURD_API int fourd_connect_ex(FOURD *cnx, const char *host, const char *user,
                               const char *password, const char *base,
                               unsigned int port, const FOURD_OPTIONS *options);
FOURD_API int fourd_close(FOURD *cnx);
FOURD_API int fourd_exec(FOURD *cnx, const char *query);
FOURD_API FOURD_LONG8 fourd_affected_rows(FOURD *cnx);
FOURD_API int fourd_errno(FOURD *cnx);
FOURD_API FOURD_LONG8 fourd_errno64(FOURD *cnx);
FOURD_API const char *fourd_error(FOURD *cnx);
FOURD_API const char *fourd_sqlstate(FOURD *cnx);
FOURD_API int fourd_is_tls_active(FOURD *cnx);
FOURD_API void fourd_free(FOURD *cnx);

FOURD_API FOURD_LONG8 fourd_num_rows(FOURD_RESULT *result);
FOURD_API FOURD_RESULT *fourd_query(FOURD *cnx, const char *query);
FOURD_API int fourd_close_statement(FOURD_RESULT *res);
FOURD_API void fourd_free_result(FOURD_RESULT *res);

FOURD_API int fourd_next_row(FOURD_RESULT *res);
FOURD_API int fourd_field_is_null(FOURD_RESULT *res, unsigned int numCol);
FOURD_API void *fourd_field(FOURD_RESULT *res, unsigned int numCol);
FOURD_API FOURD_LONG *fourd_field_long(FOURD_RESULT *res, unsigned int numCol);
FOURD_API FOURD_LONG8 *fourd_field_long8(FOURD_RESULT *res, unsigned int numCol);
FOURD_API FOURD_REAL *fourd_field_real(FOURD_RESULT *res, unsigned int numCol);
FOURD_API FOURD_BOOLEAN *fourd_field_boolean(FOURD_RESULT *res,
                                             unsigned int numCol);
FOURD_API FOURD_DURATION *fourd_field_duration(FOURD_RESULT *res,
                                              unsigned int numCol);
FOURD_API FOURD_TIMESTAMP *fourd_field_timestamp(FOURD_RESULT *res,
                                                 unsigned int numCol);
FOURD_API FOURD_STRING *fourd_field_string(FOURD_RESULT *res,
                                           unsigned int numCol);
FOURD_API FOURD_BLOB *fourd_field_blob(FOURD_RESULT *res, unsigned int numCol);
FOURD_API int fourd_field_to_string(FOURD_RESULT *res, unsigned int numCol,
                                    char **value, int *len);
FOURD_API int fourd_field_to_utf8(FOURD_RESULT *res, unsigned int numCol,
                                  char **value, int *len);

FOURD_API const char *fourd_get_column_name(FOURD_RESULT *res,
                                            unsigned int numCol);
FOURD_API FOURD_TYPE fourd_get_column_type(FOURD_RESULT *res,
                                           unsigned int numCol);
FOURD_API int fourd_num_columns(FOURD_RESULT *res);

FOURD_API FOURD_STATEMENT *fourd_prepare_statement(FOURD *cnx,
                                                   const char *query);
FOURD_API int fourd_bind_param(FOURD_STATEMENT *state, unsigned int numParam,
                               FOURD_TYPE type, void *val);
FOURD_API FOURD_RESULT *fourd_exec_statement(FOURD_STATEMENT *state);
FOURD_API void fourd_free_statement(FOURD_STATEMENT *state);

#ifdef __cplusplus
}
#endif

#endif /* FOURD_H */
