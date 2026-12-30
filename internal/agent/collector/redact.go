package collector

import (
	"errors"
	"fmt"
	"net/url"
)

// ParseCheckURL parses a check's target, which must be absolute http or https with a host. Its
// error names the URL redacted, because startup errors are logged too.
func ParseCheckURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("url %s: want an absolute http or https URL", RedactURL(raw))
	}
	return u, nil
}

// RedactURL renders a URL for a log or an error: the password becomes "xxxxx" and the query and
// fragment are cut, since tokens live there (url.Redacted keeps them). Text that does not parse is
// replaced whole.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "(unparseable URL)"
	}
	return redacted(u)
}

func redacted(u *url.URL) string {
	c := *u
	hadQuery := c.RawQuery != "" || c.ForceQuery
	c.RawQuery, c.ForceQuery, c.Fragment, c.RawFragment = "", false, "", ""
	s := c.Redacted()
	if hadQuery {
		s += "?…"
	}
	return s
}

// RedactURLError redacts, in place, the URL in every *url.Error of err's chain: net/http strips
// only the password, and a redirect's token would be printed. Call it before wrapping err, because
// fmt.Errorf formats its text at once.
func RedactURLError(err error) error {
	var ue *url.Error
	for e := err; errors.As(e, &ue); e = ue.Err {
		ue.URL = RedactURL(ue.URL)
	}
	return err
}

// RequestError redacts err for a message that already names the check's URL as shown, and drops the
// outer *url.Error when it only repeats that URL. After a redirect it stays, to say which URL
// failed.
func RequestError(shown string, err error) error {
	err = RedactURLError(err)
	// Outermost only: an inner *url.Error cannot be unwrapped out of the message around it.
	if ue, ok := err.(*url.Error); ok && ue.URL == shown { //nolint:errorlint // outermost only, on purpose
		return ue.Err
	}
	return err
}
