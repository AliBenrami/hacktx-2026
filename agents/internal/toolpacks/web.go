package toolpacks

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/html"
)

func (r *Runner) tavilyAccount(ctx context.Context, token string) (string, error) {
	var out struct {
		Account struct {
			Plan string `json:"current_plan"`
		} `json:"account"`
	}
	// Usage is a free call, so checking a key does not spend a search.
	if err := r.getJSON(ctx, r.TavilyAPI+"/usage", token, nil, &out); err != nil {
		return "", err
	}
	return strings.TrimSpace("Tavily " + out.Account.Plan), nil
}

func (r *Runner) tavily(ctx context.Context, token string, a arguments) (any, error) {
	if err := a.require("query"); err != nil {
		return nil, err
	}
	var out struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Content string `json:"content"`
		} `json:"results"`
	}
	in := map[string]any{"query": a.str("query"), "max_results": min(a.limit(), 20)}
	if err := r.postJSON(ctx, r.TavilyAPI+"/search", token, nil, in, &out); err != nil {
		return nil, err
	}
	return map[string]any{"results": out.Results}, nil
}

const maxPage = 2 << 20

// readPage fetches a public page for a model. The address comes from model
// text, so the client refuses anything that is not a public internet host.
func (r *Runner) readPage(ctx context.Context, a arguments) (any, error) {
	if err := a.require("url"); err != nil {
		return nil, err
	}
	target, err := url.Parse(a.str("url"))
	if err != nil || target.Host == "" || (target.Scheme != "http" && target.Scheme != "https") || target.User != nil {
		return nil, errors.New("use a full http or https address")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, errors.New("use a full http or https address")
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; page-reader)")
	req.Header.Set("Accept", "text/html, text/plain, application/json;q=0.9")
	resp, err := r.WebClient.Do(req)
	if err != nil {
		if errors.Is(err, errPrivateAddress) {
			return nil, errPrivateAddress
		}
		return nil, errors.New("the page could not be reached")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("the page returned status %d", resp.StatusCode)
	}
	kind := strings.ToLower(strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0]))
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPage))
	if err != nil {
		return nil, errors.New("the page could not be read")
	}
	title, text := "", string(body)
	switch {
	case kind == "text/html" || kind == "application/xhtml+xml":
		title, text = pageText(body)
	case strings.HasPrefix(kind, "text/"), strings.HasSuffix(kind, "json"), strings.HasSuffix(kind, "xml"):
	default:
		return nil, fmt.Errorf("the address is not a text page (%s)", firstNonEmpty(kind, "unknown type"))
	}
	text, cut := truncate(strings.ToValidUTF8(text, ""))
	return map[string]any{"url": resp.Request.URL.String(), "title": title, "truncated": cut || len(body) == maxPage, "content": text}, nil
}

var errPrivateAddress = errors.New("that address is not on the public internet")

// publicClient checks the address actually being dialed, after DNS and on every
// redirect, so a public name that points inside the network is refused too.
func publicClient() *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		ip, err := netip.ParseAddrPort(address)
		if err != nil || !publicAddress(ip.Addr()) || (ip.Port() != 80 && ip.Port() != 443) {
			return errPrivateAddress
		}
		return nil
	}}
	return &http.Client{
		Timeout: 20 * time.Second,
		// No proxy: the proxy would do the dialing, past the check above.
		Transport: &http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: 10 * time.Second, ForceAttemptHTTP2: true, MaxIdleConns: 4, IdleConnTimeout: 30 * time.Second},
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
}

// reserved holds ranges that netip does not classify but that are not public,
// including IPv6 forms that embed an IPv4 address.
var reserved = func() []netip.Prefix {
	var out []netip.Prefix
	for _, p := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"64:ff9b::/96", "64:ff9b:1::/48", "100::/64", "2001::/23", "2001:db8::/32", "2002::/16", "fec0::/10",
	} {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}()

func publicAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// pageText keeps the words of a page and drops markup, scripts and navigation.
func pageText(body []byte) (title, text string) {
	z := html.NewTokenizer(bytes.NewReader(body))
	var out, name strings.Builder
	skip, inTitle := 0, false
	hidden := map[string]bool{"script": true, "style": true, "noscript": true, "svg": true, "template": true, "nav": true, "iframe": true}
	block := map[string]bool{"p": true, "div": true, "br": true, "li": true, "tr": true, "section": true, "article": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "pre": true, "blockquote": true, "td": true}
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			break
		}
		switch kind {
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
			raw, _ := z.TagName()
			tag := string(raw)
			switch {
			case hidden[tag] && kind == html.StartTagToken:
				skip++
			case hidden[tag] && kind == html.EndTagToken && skip > 0:
				skip--
			case tag == "title":
				inTitle = kind == html.StartTagToken && name.Len() == 0
			case block[tag]:
				out.WriteByte('\n')
			}
		case html.TextToken:
			if inTitle {
				name.Write(z.Text())
			} else if skip == 0 {
				out.Write(z.Text())
			}
		}
	}
	var lines []string
	for _, line := range strings.Split(out.String(), "\n") {
		if line = strings.Join(strings.Fields(html.UnescapeString(line)), " "); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(strings.Fields(html.UnescapeString(name.String())), " "), strings.Join(lines, "\n")
}
