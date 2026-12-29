package fourd

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/miyako/go-fourd/internal/clib"
	"github.com/miyako/go-fourd/internal/wire"
)

// SSLMode says whether to use TLS and what to check. TLS needs the build tag
// fourd_openssl; without it, every mode but SSLDisabled is an error.
type SSLMode string

const (
	SSLDisabled   SSLMode = "disabled"    // plain text; the default
	SSLPreferred  SSLMode = "preferred"   // TLS if the server has it, or else plain text
	SSLRequired   SSLMode = "required"    // TLS with whatever certificate
	SSLVerifyCA   SSLMode = "verify_ca"   // the certificate must be signed by a known CA
	SSLVerifyFull SSLMode = "verify_full" // and be for this host
)

var sslModes = []SSLMode{SSLDisabled, SSLPreferred, SSLRequired, SSLVerifyCA, SSLVerifyFull}

// Config holds the connection settings. The zero value of a field selects its
// default.
//
// The password and all data travel unencrypted unless SSLMode says otherwise,
// and only SSLVerifyFull proves that the server is the right one.
type Config struct {
	Host     string // default: localhost
	Port     int    // default: 19812
	User     string
	Password string

	ConnectTimeout time.Duration // for connecting and logging in; default: 30 seconds
	ReadTimeout    time.Duration // the longest wait for an answer; default: none
	PageSize       int           // rows fetched at a time; default: 100

	// ImageTypes lists the wanted formats of pictures, such as "png jpg". 4D
	// returns NULL for a picture stored in none of them. By default, pictures
	// come as they are stored.
	ImageTypes string

	SSLMode     SSLMode // default: SSLDisabled
	SSLRootCert string  // PEM file with the accepted CAs; default: the system's
	SSLCert     string  // PEM file with a client certificate
	SSLKey      string  // PEM file with its key; default: SSLCert
	SSLHostname string  // the name expected in the certificate; default: Host
}

const (
	defaultHost           = "localhost"
	defaultPort           = 19812
	defaultConnectTimeout = 30 * time.Second
	defaultPageSize       = 100
	maxTimeout            = math.MaxInt32 * time.Millisecond
)

func configError(format string, args ...any) error {
	return fmt.Errorf("fourd: "+format, args...)
}

// options checks the settings and fills in the defaults.
func (c Config) options() (o wire.Options, err error) {
	mode := slices.Index(sslModes, orDefault(c.SSLMode, SSLDisabled))
	for _, s := range []string{c.Host, c.User, c.Password, c.SSLRootCert, c.SSLCert, c.SSLKey, c.SSLHostname} {
		if strings.IndexByte(s, 0) >= 0 {
			return o, errors.New("fourd: a setting contains a NUL byte")
		}
	}
	switch {
	case c.Port < 0 || c.Port > 65535:
		return o, configError("invalid port %d", c.Port)
	case c.ConnectTimeout < 0 || c.ConnectTimeout > maxTimeout:
		return o, configError("invalid connect timeout %v", c.ConnectTimeout)
	case c.ReadTimeout < 0 || c.ReadTimeout > maxTimeout:
		return o, configError("invalid read timeout %v", c.ReadTimeout)
	case c.PageSize < 0 || c.PageSize > math.MaxInt32:
		return o, configError("invalid page size %d", c.PageSize)
	case strings.ContainsFunc(c.ImageTypes, func(r rune) bool {
		return !(r < 0x80 && isNameByte(byte(r)) || strings.ContainsRune(" .-+/", r))
	}):
		return o, configError(`invalid image types %q: expected names separated by spaces, such as "png jpg"`, c.ImageTypes)
	case mode < 0:
		return o, configError("invalid sslmode %q: expected disabled, preferred, required, verify_ca or verify_full", c.SSLMode)
	case mode > 0 && !clib.HasTLS:
		return o, configError("sslmode=%s needs OpenSSL: build with -tags fourd_openssl", c.SSLMode)
	case c.SSLKey != "" && c.SSLCert == "":
		return o, configError("sslkey is set, but not sslcert")
	}
	return wire.Options{
		Host:        orDefault(c.Host, defaultHost),
		Port:        orDefault(c.Port, defaultPort),
		User:        c.User,
		Password:    c.Password,
		Timeout:     orDefault(c.ConnectTimeout, defaultConnectTimeout),
		ReadTimeout: c.ReadTimeout,
		PageSize:    orDefault(c.PageSize, defaultPageSize),
		ImageTypes:  c.ImageTypes,
		TLSMode:     mode,
		CAFile:      c.SSLRootCert,
		CertFile:    c.SSLCert,
		KeyFile:     c.SSLKey,
		TLSHostname: c.SSLHostname,
	}, nil
}

func orDefault[T comparable](value, fallback T) T {
	var zero T
	if value == zero {
		return fallback
	}
	return value
}

// String returns the DSN with the password hidden.
func (c Config) String() string {
	if c.Password != "" {
		c.Password = "***"
	}
	return strings.Replace(FormatDSN(c), ":%2A%2A%2A@", ":***@", 1)
}

// GoString keeps the password out of %#v.
func (c Config) GoString() string { return "fourd.Config(" + strconv.Quote(c.String()) + ")" }

// LogValue keeps the password out of structured logs.
func (c Config) LogValue() slog.Value { return slog.StringValue(c.String()) }

// FormatDSN returns the DSN for a configuration, including the password.
func FormatDSN(c Config) string {
	u := url.URL{Scheme: "fourd", Host: orDefault(c.Host, defaultHost), Path: "/"}
	if c.Port != 0 {
		u.Host = net.JoinHostPort(u.Host, strconv.Itoa(c.Port))
	} else if strings.Contains(u.Host, ":") {
		u.Host = "[" + u.Host + "]"
	}
	if c.Password != "" {
		u.User = url.UserPassword(c.User, c.Password)
	} else if c.User != "" {
		u.User = url.User(c.User)
	}
	q := url.Values{}
	set := func(key, value string) {
		if value != "" {
			q.Set(key, value)
		}
	}
	set("connect_timeout", formatTimeout(c.ConnectTimeout))
	set("read_timeout", formatTimeout(c.ReadTimeout))
	if c.PageSize != 0 {
		set("page_size", strconv.Itoa(c.PageSize))
	}
	set("image_types", c.ImageTypes)
	set("sslmode", string(c.SSLMode))
	set("sslrootcert", c.SSLRootCert)
	set("sslcert", c.SSLCert)
	set("sslkey", c.SSLKey)
	set("sslhostname", c.SSLHostname)
	u.RawQuery = q.Encode()
	return u.String()
}

func formatTimeout(d time.Duration) string {
	switch {
	case d == 0:
		return ""
	case d%time.Second == 0:
		return strconv.FormatInt(int64(d/time.Second), 10)
	}
	return d.String()
}

// ParseDSN parses a data source name:
//
//	fourd://user:password@host:port/?key=value&…
//
// The keys are connect_timeout, read_timeout (in seconds, or as in "1500ms"),
// page_size, image_types, sslmode, sslrootcert, sslcert, sslkey and
// sslhostname; [Config] describes them. Special characters in the user name and
// password have to be percent-encoded; [FormatDSN] does it.
func ParseDSN(dsn string) (Config, error) {
	var c Config
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme != "fourd" || u.Opaque != "" {
		// The error of url.Parse may quote the password.
		return c, errors.New("fourd: invalid DSN: expected fourd://user:password@host:port/?key=value, " +
			"with special characters percent-encoded")
	}
	if u.Path != "" && u.Path != "/" || u.Fragment != "" {
		return c, errors.New("fourd: invalid DSN: nothing but ?key=value can follow the host, as a 4D server has one database " +
			"(a / or # in the password must be percent-encoded)")
	}
	if strings.Contains(u.RawQuery, "@") || strings.Contains(u.Hostname(), ":") && !strings.HasPrefix(u.Host, "[") {
		return c, errors.New("fourd: invalid DSN: special characters must be percent-encoded, and an IPv6 address needs [brackets]")
	}
	c.Host = u.Hostname()
	if port := u.Port(); port != "" {
		if c.Port, err = strconv.Atoi(port); err != nil || c.Port < 1 || c.Port > 65535 {
			return Config{}, errors.New("fourd: invalid port in the DSN")
		}
	}
	if u.User != nil {
		c.User = u.User.Username()
		c.Password, _ = u.User.Password()
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return Config{}, errors.New("fourd: invalid settings in the DSN: expected ?key=value&key=value")
	}
	for key, values := range q {
		if len(values) != 1 {
			return Config{}, configError("the DSN sets %s more than once", key)
		}
		if err := c.set(key, values[0]); err != nil {
			return Config{}, err
		}
	}
	if _, err := c.options(); err != nil {
		return Config{}, err
	}
	return c, nil
}

func (c *Config) set(key, value string) (err error) {
	switch key {
	case "connect_timeout":
		if c.ConnectTimeout, err = parseTimeout(value); err == nil && c.ConnectTimeout == 0 {
			err = errors.New("must not be 0")
		}
	case "read_timeout":
		c.ReadTimeout, err = parseTimeout(value)
	case "page_size":
		if c.PageSize, err = strconv.Atoi(value); err != nil || c.PageSize < 1 {
			err = errors.New("expected a number of rows")
		}
	case "image_types":
		c.ImageTypes = value
	case "sslmode":
		c.SSLMode = SSLMode(strings.ReplaceAll(strings.ToLower(value), "-", "_"))
	case "sslrootcert":
		c.SSLRootCert = value
	case "sslcert":
		c.SSLCert = value
	case "sslkey":
		c.SSLKey = value
	case "sslhostname":
		c.SSLHostname = value
	default:
		return configError("unknown setting %q in the DSN", key)
	}
	if err != nil {
		return configError("invalid %s in the DSN: %w", key, err)
	}
	return nil
}

func parseTimeout(value string) (time.Duration, error) {
	if seconds, err := strconv.ParseInt(value, 10, 32); err == nil {
		return time.Duration(seconds) * time.Second, nil
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		return 0, errors.New(`expected seconds, or a duration such as "1500ms"`)
	}
	return d, nil
}
