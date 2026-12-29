/*
 * fourd-go - the C side of the border between Go and lib4d_sql.
 *
 * Every function that talks to the network handles one request, so that Go
 * crosses the border once per page. Only fgo_abort() may be called while
 * another call on the same connection is running.
 *
 * Copyright (c) 2026 Keisuke Miyako
 * SPDX-License-Identifier: MIT
 */
#ifndef FGO_SHIM_H
#define FGO_SHIM_H

#include <stddef.h>
#include <stdint.h>

typedef struct fgo_conn fgo_conn;
typedef struct fgo_result fgo_result;

typedef struct {
	char *address; /* numeric */
	char *host; /* the name in the certificate, unless tls_hostname is set */
	unsigned int port;
	char *user;
	char *password;
	char *image_types;
	unsigned int address_timeout_ms; /* for the TCP connection alone */
	unsigned int connect_timeout_ms; /* for each step */
	unsigned int read_timeout_ms;
	unsigned int page_size;
	int tls_mode; /* FOURD_TLS_MODE */
	char *tls_ca_file;
	char *tls_cert_file;
	char *tls_key_file;
	char *tls_hostname;
} fgo_options;

typedef struct {
	int64_t code; /* 4D's number, or -1 */
	int lost; /* the connection cannot be used any more */
	int reached; /* fgo_connect: the address accepted the connection */
	char message[2048];
} fgo_error;

typedef struct {
	int is_result_set;
	int64_t affected;

	/* one type byte and a NUL-terminated name per column; fgo_exec() only */
	unsigned int column_count;
	char *columns;
	size_t columns_length;

	/* per cell '0' for NULL, or '1' and the value as it is on the wire */
	unsigned int row_count;
	char *rows;
	size_t rows_length;
	int more; /* another page is to be fetched */
} fgo_page;

fgo_conn *fgo_new(void);
int fgo_connect(fgo_conn *c, const fgo_options *options, fgo_error *error);
void fgo_abort(fgo_conn *c);
int fgo_is_alive(fgo_conn *c);
int fgo_is_tls_active(fgo_conn *c);
void fgo_log_out(fgo_conn *c); /* and closes the socket */
void fgo_free(fgo_conn *c); /* does not talk to the server */

/* Both leave `page` to be released with fgo_release_page(), also on failure.
 * `*result` is set only if there are more pages. */
int fgo_exec(fgo_conn *c, const char *sql, unsigned int parameter_count, const unsigned char *parameters,
	size_t parameters_length, fgo_result **result, fgo_page *page, fgo_error *error);
int fgo_fetch(fgo_conn *c, fgo_result *result, fgo_page *page, fgo_error *error);
void fgo_release_page(fgo_page *page);
void fgo_free_result(fgo_conn *c, fgo_result *result); /* closes the statement on the server */

void fgo_free_secret(char *secret);
const char *fgo_library_version(void);

#endif
