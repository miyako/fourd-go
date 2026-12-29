/*
 * fourd-go - the C side of the border between Go and lib4d_sql.
 *
 * This is the only file that uses the library's internals (fourd_int.h):
 *
 *  - It opens the socket itself. fourd_connect_ex() cannot be interrupted while
 *    it connects, and it waits with select(), which must not be used with the
 *    high descriptor numbers that a busy Go program has.
 *  - It logs in with the wanted picture formats, for which there is no option.
 *  - It asks whether the next bytes from the server would be the start of a
 *    reply (out_of_step). If not, the connection is given up.
 *  - It packs values with the library's own serializer.
 *
 * Copyright (c) 2026 Keisuke Miyako
 * SPDX-License-Identifier: MIT
 */
#include "fourd_int.h"
#include "shim.h"

#ifdef _WIN32
#  include <windows.h>
#else
#  include <fcntl.h>
#  include <netinet/tcp.h>
#  include <poll.h>
#  include <pthread.h>
#  include <signal.h>
#endif
#ifdef FOURD_WITH_TLS
#  include <openssl/err.h>
#  include <openssl/ssl.h>
#endif

#define CONNECT_POLL_MS 20

struct fgo_conn {
	FOURD *server;

	/* The library closes its socket when it sees fit, and the number may be
	 * another file's a moment later. fgo_abort() therefore has a duplicate. */
	SOCKET abort_socket;
	int aborted;
#ifdef _WIN32
	SRWLOCK lock; /* guards the two above */
#else
	pthread_mutex_t lock;
#endif
};

struct fgo_result {
	FOURD_RESULT library;
};

/* ------------------------------------------------------------------------ */
/* Platform                                                                 */
/* ------------------------------------------------------------------------ */

#ifdef _WIN32
static void lock_init(fgo_conn *c) { InitializeSRWLock(&c->lock); }
static void lock_destroy(fgo_conn *c) { (void)c; }
static void lock(fgo_conn *c) { AcquireSRWLockExclusive(&c->lock); }
static void unlock(fgo_conn *c) { ReleaseSRWLockExclusive(&c->lock); }

typedef int signal_state;
static void enter(signal_state *state) { *state = 0; }
static void leave(const signal_state *state) { (void)state; }

static int last_error(void) { return WSAGetLastError(); }
static int in_progress(int error) { return error == WSAEWOULDBLOCK || error == WSAEINPROGRESS; }

static int set_nonblocking(SOCKET fd, int on)
{
	u_long mode = on ? 1 : 0;

	return ioctlsocket(fd, FIONBIO, &mode);
}

static SOCKET duplicate_socket(SOCKET fd)
{
	WSAPROTOCOL_INFOW info;

	if (WSADuplicateSocketW(fd, GetCurrentProcessId(), &info) != 0) {
		return INVALID_SOCKET;
	}
	return WSASocketW(FROM_PROTOCOL_INFO, FROM_PROTOCOL_INFO, FROM_PROTOCOL_INFO, &info, 0, WSA_FLAG_OVERLAPPED);
}

static void interrupt_socket(SOCKET fd)
{
	shutdown(fd, SD_BOTH);
	CancelIoEx((HANDLE)fd, NULL); /* shutdown() need not wake a recv() that is waiting */
}

static SOCKET new_socket(const struct addrinfo *address)
{
	SOCKET fd = WSASocketW(address->ai_family, address->ai_socktype, address->ai_protocol, NULL, 0,
		WSA_FLAG_OVERLAPPED);

	if (fd != INVALID_SOCKET) {
		SetHandleInformation((HANDLE)fd, HANDLE_FLAG_INHERIT, 0);
	}
	return fd;
}

/* More than 0 when connected or failed, 0 if neither yet, -1 for an error. */
static int wait_connected(SOCKET fd, int milliseconds)
{
	fd_set writable, failed;
	struct timeval timeout = {0, milliseconds * 1000};

	FD_ZERO(&writable);
	FD_ZERO(&failed);
	FD_SET(fd, &writable);
	FD_SET(fd, &failed);
	return select(0, NULL, &writable, &failed, &timeout);
}
#else
static void lock_init(fgo_conn *c) { pthread_mutex_init(&c->lock, NULL); }
static void lock_destroy(fgo_conn *c) { pthread_mutex_destroy(&c->lock); }
static void lock(fgo_conn *c) { pthread_mutex_lock(&c->lock); }
static void unlock(fgo_conn *c) { pthread_mutex_unlock(&c->lock); }

/* The Go runtime sends signals to its threads, for instance while profiling.
 * The library takes an interrupted recv() for a broken connection, so signals
 * have to wait until it is done. A SIGPIPE of our own, for a connection that
 * the server has closed, is dropped; the failed write says the same. */
typedef struct {
	sigset_t mask;
	int pipe_was_pending;
} signal_state;

static int pipe_is_pending(void)
{
	sigset_t pending;

	return sigpending(&pending) == 0 && sigismember(&pending, SIGPIPE) == 1;
}

static void enter(signal_state *state)
{
	sigset_t blocked;

	sigfillset(&blocked);
	sigdelset(&blocked, SIGSEGV);
	sigdelset(&blocked, SIGBUS);
	sigdelset(&blocked, SIGFPE);
	sigdelset(&blocked, SIGILL);
	sigdelset(&blocked, SIGABRT);
	sigdelset(&blocked, SIGTRAP);
	pthread_sigmask(SIG_BLOCK, &blocked, &state->mask);
	state->pipe_was_pending = pipe_is_pending();
}

static void leave(const signal_state *state)
{
	if (!state->pipe_was_pending && pipe_is_pending()) {
		sigset_t pipe;
		int signal;

		sigemptyset(&pipe);
		sigaddset(&pipe, SIGPIPE);
		sigwait(&pipe, &signal);
	}
	pthread_sigmask(SIG_SETMASK, &state->mask, NULL);
}

static int last_error(void) { return errno; }
static int in_progress(int error) { return error == EINPROGRESS || error == EAGAIN || error == EWOULDBLOCK; }

static int set_nonblocking(SOCKET fd, int on)
{
	int flags = fcntl(fd, F_GETFL, 0);

	return flags < 0 ? -1 : fcntl(fd, F_SETFL, on ? flags | O_NONBLOCK : flags & ~O_NONBLOCK);
}

static SOCKET duplicate_socket(SOCKET fd) { return fcntl(fd, F_DUPFD_CLOEXEC, 0); }
static void interrupt_socket(SOCKET fd) { shutdown(fd, SHUT_RDWR); }

static SOCKET new_socket(const struct addrinfo *address)
{
	SOCKET fd = socket(address->ai_family, address->ai_socktype, address->ai_protocol);

	if (fd != INVALID_SOCKET) {
		fcntl(fd, F_SETFD, FD_CLOEXEC);
	}
	return fd;
}

static int wait_connected(SOCKET fd, int milliseconds)
{
	struct pollfd p = {fd, POLLOUT, 0};

	return poll(&p, 1, milliseconds);
}
#endif

static void describe_error(int error, char *buffer, size_t size)
{
#ifdef _WIN32
	DWORD length;

	buffer[0] = '\0';
	length = FormatMessageA(FORMAT_MESSAGE_FROM_SYSTEM | FORMAT_MESSAGE_IGNORE_INSERTS, NULL, (DWORD)error, 0,
		buffer, (DWORD)size, NULL);
	while (length > 0 && (buffer[length - 1] == '\n' || buffer[length - 1] == '\r' || buffer[length - 1] == ' ')) {
		buffer[--length] = '\0';
	}
	if (length == 0) {
		snprintf(buffer, size, "socket error %d", error);
	}
#else
	snprintf(buffer, size, "%s", strerror(error));
#endif
}

/* ------------------------------------------------------------------------ */
/* Errors                                                                   */
/* ------------------------------------------------------------------------ */

static int fail(fgo_error *error, int64_t code, const char *message)
{
	error->code = code;
	snprintf(error->message, sizeof(error->message), "%s", message);
	return -1;
}

/* Gives the connection up if the next bytes would not be a reply. */
static int check_in_step(fgo_conn *c)
{
	if (c->server->connected && fourd_internal(c->server)->out_of_step) {
		fourd_socket_disconnect(c->server);
	}
	return c->server->connected;
}

/* Hands over the library's error. */
static int library_failed(fgo_conn *c, fgo_error *error)
{
	fail(error, c->server->error_code != 0 ? c->server->error_code : -1, c->server->error_string);
	error->lost = !check_in_step(c);
	return -1;
}

static void clear_tls_errors(void)
{
#ifdef FOURD_WITH_TLS
	/* OpenSSL keeps its errors per thread, and goroutines change threads. */
	ERR_clear_error();
#endif
}

/* ------------------------------------------------------------------------ */
/* Connections                                                              */
/* ------------------------------------------------------------------------ */

fgo_conn *fgo_new(void)
{
	fgo_conn *c = calloc(1, sizeof(*c));

	if (!c) {
		return NULL;
	}
	c->server = fourd_init();
	if (!c->server) {
		free(c);
		return NULL;
	}
	c->abort_socket = INVALID_SOCKET;
	lock_init(c);
	return c;
}

static int is_aborted(fgo_conn *c)
{
	int aborted;

	lock(c);
	aborted = c->aborted;
	unlock(c);
	return aborted;
}

/* Makes `fd` the socket that fgo_abort() interrupts; INVALID_SOCKET for none. */
static int watch_socket(fgo_conn *c, SOCKET fd)
{
	SOCKET copy = fd != INVALID_SOCKET ? duplicate_socket(fd) : INVALID_SOCKET;
	int ok = copy != INVALID_SOCKET;

	lock(c);
	if (c->abort_socket != INVALID_SOCKET) {
		closesocket(c->abort_socket);
	}
	c->abort_socket = copy;
	if (c->aborted) {
		ok = 0;
	}
	unlock(c);
	return ok;
}

void fgo_abort(fgo_conn *c)
{
	lock(c);
	c->aborted = 1;
	if (c->abort_socket != INVALID_SOCKET) {
		interrupt_socket(c->abort_socket);
	}
	unlock(c);
}

static int open_socket(fgo_conn *c, const fgo_options *options, fgo_error *error)
{
	struct addrinfo hints, *address = NULL;
	char port[16], reason[256];
	SOCKET fd;
	unsigned int waited = 0;
	int one = 1, failure = 0, ready;

	memset(&hints, 0, sizeof(hints));
	hints.ai_flags = AI_NUMERICHOST;
	hints.ai_family = AF_UNSPEC;
	hints.ai_socktype = SOCK_STREAM;
	hints.ai_protocol = IPPROTO_TCP;
	snprintf(port, sizeof(port), "%u", options->port);
	if (getaddrinfo(options->address, port, &hints, &address) != 0) {
		return fail(error, -1, "invalid address");
	}
	fd = new_socket(address);
	if (fd == INVALID_SOCKET || set_nonblocking(fd, 1) != 0) {
		failure = last_error();
	} else if (connect(fd, address->ai_addr, (int)address->ai_addrlen) != 0) {
		failure = last_error();
		if (in_progress(failure)) {
			failure = 0;
			while ((ready = wait_connected(fd, CONNECT_POLL_MS)) == 0) {
				waited += CONNECT_POLL_MS;
				if (is_aborted(c) || waited >= options->address_timeout_ms) {
					closesocket(fd);
					freeaddrinfo(address);
					return fail(error, -1, "timed out");
				}
			}
			if (ready < 0) {
				failure = last_error();
			} else {
				socklen_t size = sizeof(failure);

				if (getsockopt(fd, SOL_SOCKET, SO_ERROR, (char *)&failure, &size) != 0) {
					failure = last_error();
				}
			}
		}
	}
	freeaddrinfo(address);
	if (failure == 0 && set_nonblocking(fd, 0) != 0) {
		failure = last_error();
	}
	if (failure != 0) {
		describe_error(failure, reason, sizeof(reason));
		if (fd != INVALID_SOCKET) {
			closesocket(fd);
		}
		return fail(error, -1, reason);
	}
	setsockopt(fd, IPPROTO_TCP, TCP_NODELAY, (const char *)&one, sizeof(one));
	setsockopt(fd, SOL_SOCKET, SO_KEEPALIVE, (const char *)&one, sizeof(one));
	if (!watch_socket(c, fd)) {
		closesocket(fd);
		return fail(error, -1, is_aborted(c) ? "interrupted" : "cannot duplicate the socket");
	}
	c->server->socket = fd;
	c->server->connected = 1;
	error->reached = 1;
	return 0;
}

static char *copy_string(const char *text)
{
	size_t size;
	char *copy;

	if (!text || !*text) {
		return NULL;
	}
	size = strlen(text) + 1;
	copy = malloc(size);
	return copy ? memcpy(copy, text, size) : NULL;
}

static int connect_and_log_in(fgo_conn *c, const fgo_options *options, fgo_error *error)
{
	FOURD *server = c->server;
	FOURD_INTERNAL *internal = fourd_internal(server);
	int status;

	/* fourd_free() frees the copies. */
	internal->host = copy_string(options->host);
	internal->tls_hostname = copy_string(options->tls_hostname);
	internal->tls_ca_file = copy_string(options->tls_ca_file);
	internal->tls_cert_file = copy_string(options->tls_cert_file);
	internal->tls_key_file = copy_string(options->tls_key_file);
	internal->port = options->port;
	internal->options.tls_hostname = internal->tls_hostname;
	internal->options.tls_ca_file = internal->tls_ca_file;
	internal->options.tls_cert_file = internal->tls_cert_file;
	internal->options.tls_key_file = internal->tls_key_file;
	internal->options.tls_mode = (FOURD_TLS_MODE)options->tls_mode;
	internal->options.connect_timeout_ms = options->connect_timeout_ms;
	internal->options.fetch_page_size = options->page_size;

	if (open_socket(c, options, error) != 0) {
		return -1;
	}
	if (options->tls_mode != FOURD_TLS_DISABLED) {
		status = fourd_tls_start(server, (FOURD_TLS_MODE)options->tls_mode);
		if (status != FOURD_OK && options->tls_mode == FOURD_TLS_PREFERRED && !is_aborted(c)) {
			fourd_socket_disconnect(server);
			if (open_socket(c, options, error) != 0) {
				return -1;
			}
			status = FOURD_OK;
			fourd_set_error(server, 0, "");
			clear_tls_errors();
		}
		if (status != FOURD_OK) {
			return library_failed(c, error);
		}
	}
	if (fourd_protocol_login(server, options->user, options->password,
			options->image_types ? options->image_types : "") != FOURD_OK) {
		return library_failed(c, error);
	}
	fourd_socket_set_timeouts(server, options->read_timeout_ms);
	return 0;
}

int fgo_connect(fgo_conn *c, const fgo_options *options, fgo_error *error)
{
	signal_state signals;
	int status;

	enter(&signals);
	clear_tls_errors();
	status = connect_and_log_in(c, options, error);
	if (status != 0) {
		fourd_socket_disconnect(c->server);
		watch_socket(c, INVALID_SOCKET);
	}
	leave(&signals);
	return status;
}

/* The server only ever answers, so an idle connection has nothing to read. If
 * it does, the server has closed it or it has lost its place. */
int fgo_is_alive(fgo_conn *c)
{
	FOURD *server = c->server;
	signal_state signals;
	int alive = 0, n;
	char byte;

	if (!server->connected || is_aborted(c)) {
		return 0;
	}
	enter(&signals);
	if (set_nonblocking(server->socket, 1) == 0) {
#ifdef FOURD_WITH_TLS
		SSL *tls = fourd_internal(server)->tls;

		if (server->tls_active && tls) {
			clear_tls_errors();
			n = SSL_peek(tls, &byte, 1); /* also takes in new session tickets */
			alive = n <= 0 && SSL_get_error(tls, n) == SSL_ERROR_WANT_READ;
			clear_tls_errors();
		} else
#endif
		{
			n = (int)recv(server->socket, &byte, 1, MSG_PEEK);
			alive = n < 0 && in_progress(last_error());
		}
		if (set_nonblocking(server->socket, 0) != 0) {
			alive = 0;
		}
	}
	leave(&signals);
	return alive;
}

int fgo_is_tls_active(fgo_conn *c)
{
	return fourd_is_tls_active(c->server);
}

void fgo_log_out(fgo_conn *c)
{
	signal_state signals;

	enter(&signals);
	clear_tls_errors();
	if (!is_aborted(c)) {
		fourd_close(c->server);
	}
	fourd_socket_disconnect(c->server);
	leave(&signals);
}

void fgo_free(fgo_conn *c)
{
	signal_state signals;

	enter(&signals);
	fourd_socket_disconnect(c->server);
	fourd_free(c->server);
	watch_socket(c, INVALID_SOCKET);
	leave(&signals);
	lock_destroy(c);
	free(c);
}

/* ------------------------------------------------------------------------ */
/* Statements                                                               */
/* ------------------------------------------------------------------------ */

/* Parameters come as a type byte and the value; numbers in this machine's byte
 * order, text and bytes after an int32 length in code units or bytes. */
static int bind_parameters(FOURD_STATEMENT *statement, unsigned int count, const unsigned char *data, size_t length)
{
	const unsigned char *end = data + length;
	unsigned int i;

	for (i = 0; i < count; i++) {
		FOURD_TYPE type;
		int status;

		if (data == end) {
			return -1;
		}
		type = (FOURD_TYPE)*data++;
		if (type == VK_STRING || type == VK_BLOB) {
			int32_t units;
			size_t bytes;

			if ((size_t)(end - data) < sizeof(units)) {
				return -1;
			}
			memcpy(&units, data, sizeof(units));
			data += sizeof(units);
			if (units < 0) {
				return -1;
			}
			bytes = (size_t)units * (type == VK_STRING ? 2 : 1);
			if ((size_t)(end - data) < bytes) {
				return -1;
			}
			if (type == VK_STRING) {
				FOURD_STRING text = {units, (unsigned char *)data};

				status = fourd_bind_param(statement, i, type, &text);
			} else {
				FOURD_BLOB blob = {units, (void *)data};

				status = fourd_bind_param(statement, i, type, &blob);
			}
			data += bytes;
		} else {
			uint64_t value = 0; /* aligned for every type */
			int size = vk_sizeof(type);

			if (size <= 0 || size > (int)sizeof(value) || end - data < size) {
				return -1;
			}
			memcpy(&value, data, (size_t)size);
			status = fourd_bind_param(statement, i, type, &value);
			data += size;
		}
		if (status != FOURD_OK) {
			return -1;
		}
	}
	return data == end ? 0 : -1;
}

static int describe_columns(FOURD_RESULT *result, fgo_page *page)
{
	FOURD_BUF buffer;
	unsigned int i;
	int status = 0;

	fourd_buf_init(&buffer);
	page->column_count = result->row_type.nbColumn;
	for (i = 0; i < page->column_count; i++) {
		const char *name = fourd_get_column_name(result, i);

		status |= fourd_buf_append_char(&buffer, (char)fourd_get_column_type(result, i));
		status |= fourd_buf_append(&buffer, name, strlen(name) + 1);
	}
	page->columns = buffer.data;
	page->columns_length = buffer.len;
	return status;
}

/* Packs the next page of rows, which is fetched unless it came with the reply
 * to the statement. */
static int pack_rows(fgo_conn *c, FOURD_RESULT *result, fgo_page *page, fgo_error *error)
{
	FOURD_BUF buffer;
	unsigned int i, next = 0, columns = result->row_type.nbColumn;
	int status = 0, row;

	fourd_buf_init(&buffer);
	do {
		row = fourd_next_row(result);
		if (row <= 0) {
			break;
		}
		page->row_count++;
		for (i = 0; i < columns; i++) {
			const void *value = fourd_field(result, i);

			status |= fourd_buf_append_char(&buffer, value ? '1' : '0');
			if (value) {
				status |= fourd_serialize_value(&buffer, fourd_get_column_type(result, i), value);
			}
		}
		next = (unsigned int)result->numRow + 1;
	} while (status == 0 && next < result->first_row + result->row_count_sent);
	page->rows = buffer.data;
	page->rows_length = buffer.len;
	if (row < 0) {
		return library_failed(c, error);
	}
	if (status != 0) {
		return fail(error, 0, "out of memory");
	}
	page->more = row > 0 && next < result->row_count;
	return 0;
}

/* Closes the statement on the server, if it is open, and frees the result. */
static void finish_result(fgo_conn *c, FOURD_RESULT *result)
{
	fourd_free_result(result);
	check_in_step(c);
}

int fgo_exec(fgo_conn *c, const char *sql, unsigned int parameter_count, const unsigned char *parameters,
	size_t parameters_length, fgo_result **result, fgo_page *page, fgo_error *error)
{
	FOURD_STATEMENT *statement;
	FOURD_RESULT *r;
	signal_state signals;
	int status = 0;

	*result = NULL;
	statement = fourd_prepare_statement(c->server, sql);
	if (!statement || bind_parameters(statement, parameter_count, parameters, parameters_length) != 0) {
		fourd_free_statement(statement);
		return fail(error, 0, "cannot prepare the statement: out of memory");
	}
	enter(&signals);
	clear_tls_errors();
	r = fourd_exec_statement(statement);
	fourd_free_statement(statement);
	if (!r) {
		status = library_failed(c, error);
	} else if (r->resultType == RESULT_SET) {
		page->is_result_set = 1;
		if (describe_columns(r, page) != 0) {
			status = fail(error, 0, "out of memory");
		} else if (r->row_count > 0) {
			status = pack_rows(c, r, page, error);
		}
	} else {
		page->affected = fourd_affected_rows(c->server);
	}
	if (r) {
		if (status == 0 && page->more) {
			*result = (fgo_result *)r;
		} else {
			finish_result(c, r);
		}
	}
	leave(&signals);
	return status;
}

int fgo_fetch(fgo_conn *c, fgo_result *result, fgo_page *page, fgo_error *error)
{
	signal_state signals;
	int status;

	enter(&signals);
	clear_tls_errors();
	status = pack_rows(c, &result->library, page, error);
	leave(&signals);
	return status;
}

void fgo_release_page(fgo_page *page)
{
	free(page->columns);
	free(page->rows);
	page->columns = page->rows = NULL;
}

void fgo_free_result(fgo_conn *c, fgo_result *result)
{
	signal_state signals;

	enter(&signals);
	clear_tls_errors();
	if (is_aborted(c)) {
		fourd_socket_disconnect(c->server);
	}
	finish_result(c, &result->library);
	leave(&signals);
}

void fgo_free_secret(char *secret)
{
	volatile char *p = secret;

	while (p && *p) {
		*p++ = '\0';
	}
	free(secret);
}

const char *fgo_library_version(void)
{
	return fourd_library_version();
}
