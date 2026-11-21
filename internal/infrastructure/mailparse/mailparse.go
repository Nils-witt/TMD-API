// Package mailparse reads raw mail (RFC 5322, MIME) into the parts the
// import needs: the addresses, the subject, the text and the attachments.
package mailparse

import (
	"bytes"
	"fmt"
	"io"
	"mime"
	"path"
	"strings"
	"unicode"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset" // decodes the common non-UTF-8 charsets
	"github.com/emersion/go-message/mail"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// maxFilenameLength bounds an attachment's file name (message_files).
const maxFilenameLength = 255

// Parser implements usecase.EmailParser.
type Parser struct{}

// New returns a Parser.
func New() Parser { return Parser{} }

// Parse reads raw. Parts in an unknown charset or transfer encoding are
// kept as they are rather than failing the mail.
func (Parser) Parse(raw []byte) (domain.ParsedEmail, error) {
	e, err := message.Read(bytes.NewReader(raw))
	if err != nil && !tolerable(err) {
		return domain.ParsedEmail{}, fmt.Errorf("reading the mail: %w", err)
	}
	h := mail.Header{Header: e.Header}
	var p domain.ParsedEmail
	if from, err := h.AddressList("From"); err == nil && len(from) > 0 {
		p.FromAddress = strings.ToLower(from[0].Address)
		p.FromName = strings.TrimSpace(from[0].Name)
	} else if err != nil {
		// A malformed From is kept as written, without a name.
		p.FromAddress = strings.ToLower(strings.Trim(strings.TrimSpace(h.Get("From")), "<>"))
	}
	p.To = addresses(h, "To")
	p.Cc = addresses(h, "Cc")
	if s, err := h.Subject(); err == nil {
		p.Subject = strings.TrimSpace(s)
	} else {
		p.Subject = strings.TrimSpace(h.Get("Subject"))
	}
	if id, err := h.MessageID(); err == nil {
		p.MessageID = id
	}
	if t, err := h.Date(); err == nil && !t.IsZero() {
		t = t.UTC()
		p.SentAt = &t
	}

	var plain, html string
	var havePlain, haveHTML bool
	walkErr := e.Walk(func(_ []int, part *message.Entity, err error) error {
		if err != nil && !tolerable(err) {
			return err
		}
		mediaType, params, _ := part.Header.ContentType()
		mediaType = strings.ToLower(mediaType)
		if mediaType == "" {
			mediaType = "text/plain"
		}
		if strings.HasPrefix(mediaType, "multipart/") {
			return nil
		}
		disp, dispParams, _ := part.Header.ContentDisposition()
		filename := dispParams["filename"]
		if filename == "" {
			filename = params["name"]
		}
		body, err := io.ReadAll(part.Body)
		if err != nil && !tolerable(err) {
			return fmt.Errorf("reading a part: %w", err)
		}
		isText := mediaType == "text/plain" || mediaType == "text/html"
		if isText && !strings.EqualFold(disp, "attachment") && filename == "" {
			switch {
			case mediaType == "text/plain" && !havePlain:
				plain, havePlain = string(body), true
				return nil
			case mediaType == "text/html" && !haveHTML:
				html, haveHTML = string(body), true
				return nil
			}
		}
		p.Attachments = append(p.Attachments, domain.EmailAttachment{
			Filename:    attachmentName(filename, mediaType, len(p.Attachments)+1),
			ContentType: mediaType,
			Content:     body,
		})
		return nil
	})
	if walkErr != nil {
		return domain.ParsedEmail{}, fmt.Errorf("reading the mail: %w", walkErr)
	}
	switch {
	case havePlain && strings.TrimSpace(plain) != "":
		p.Text = normalizeText(plain)
	case haveHTML:
		p.Text = HTMLToText(html)
	default:
		p.Text = normalizeText(plain)
	}
	return p, nil
}

// tolerable reports whether err leaves the part readable as it is.
func tolerable(err error) bool {
	return message.IsUnknownCharset(err) || message.IsUnknownEncoding(err)
}

// addresses returns the bare addresses of the header key, lower case and
// without repeats.
func addresses(h mail.Header, key string) []string {
	list, err := h.AddressList(key)
	out := []string{}
	if err != nil {
		// Fall back to anything that looks like an address.
		for _, f := range strings.FieldsFunc(h.Get(key), func(r rune) bool { return r == ',' || r == ';' }) {
			f = strings.TrimSpace(f)
			if i := strings.LastIndex(f, "<"); i >= 0 {
				f = strings.TrimSuffix(f[i+1:], ">")
			}
			if strings.Contains(f, "@") {
				out = appendUnique(out, strings.ToLower(strings.TrimSpace(f)))
			}
		}
		return out
	}
	for _, a := range list {
		if a.Address != "" {
			out = appendUnique(out, strings.ToLower(a.Address))
		}
	}
	return out
}

func appendUnique(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

// attachmentName returns a safe file name: name without directories and
// control characters, or attachment-n with an extension for mediaType.
func attachmentName(name, mediaType string, n int) string {
	if dec, err := new(mime.WordDecoder).DecodeHeader(name); err == nil {
		name = dec
	}
	name = strings.ReplaceAll(name, "\\", "/")
	name = path.Base(name)
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(name))
	if name == "" || name == "." || name == "/" {
		name = fmt.Sprintf("attachment-%d", n)
		if exts, _ := mime.ExtensionsByType(mediaType); len(exts) > 0 {
			name += exts[0]
		} else if mediaType == "message/rfc822" {
			name += ".eml"
		}
	}
	if r := []rune(name); len(r) > maxFilenameLength {
		name = string(r[:maxFilenameLength])
	}
	return name
}

// normalizeText unifies line ends and drops trailing blanks of lines and
// runs of more than one empty line.
func normalizeText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := 0
	for _, l := range lines {
		l = strings.TrimRightFunc(l, unicode.IsSpace)
		if l == "" {
			blank++
			if blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
