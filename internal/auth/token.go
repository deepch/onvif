package auth

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/xml"
	"strings"
)

const (
	wsseNS             = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd"
	wsuNS              = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd"
	passwordDigestType = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordDigest"
	passwordTextType   = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-username-token-profile-1.0#PasswordText"
	nonceEncodingType  = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-soap-message-security-1.0#Base64Binary"

	soap11NS = "http://schemas.xmlsoap.org/soap/envelope/"
	soap12NS = "http://www.w3.org/2003/05/soap-envelope"
)

// PasswordDigest returns Base64(SHA-1(nonce, then created, then password)).
//
// nonce is the raw nonce bytes, not their base64 form. created is the
// exact string written into the Created element, encoded as UTF-8.
// password is encoded as UTF-8. SHA-1 is the UsernameToken profile
// algorithm; ONVIF devices require it.
func PasswordDigest(nonce []byte, created, password string) string {
	h := sha1.New()
	h.Write(nonce)
	h.Write([]byte(created))
	h.Write([]byte(password))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// usernameToken builds the wsse:Security header block. For PasswordDigest
// with a non-empty expires it writes a wsu:Timestamp (created, expires)
// before the UsernameToken.
// The digest hashes only the UsernameToken Created string.
func usernameToken(envelopePrefix, soapNS, username, password string, digest bool, nonce []byte, created, expires string) string {
	var b strings.Builder
	b.WriteString(`<Security xmlns="`)
	b.WriteString(wsseNS)
	b.WriteString(`" `)
	b.WriteString(mustUnderstand(envelopePrefix, soapNS))
	b.WriteString(`>`)
	if digest && expires != "" {
		b.WriteString(`<Timestamp xmlns="`)
		b.WriteString(wsuNS)
		b.WriteString(`"><Created>`)
		xmlEscape(&b, created)
		b.WriteString(`</Created><Expires>`)
		xmlEscape(&b, expires)
		b.WriteString(`</Expires></Timestamp>`)
	}
	b.WriteString(`<UsernameToken><Username>`)
	xmlEscape(&b, username)
	b.WriteString(`</Username><Password Type="`)
	if digest {
		b.WriteString(passwordDigestType)
	} else {
		b.WriteString(passwordTextType)
	}
	b.WriteString(`">`)
	if digest {
		b.WriteString(PasswordDigest(nonce, created, password))
	} else {
		xmlEscape(&b, password)
	}
	b.WriteString(`</Password>`)
	if digest {
		b.WriteString(`<Nonce EncodingType="`)
		b.WriteString(nonceEncodingType)
		b.WriteString(`">`)
		b.WriteString(base64.StdEncoding.EncodeToString(nonce))
		b.WriteString(`</Nonce><Created xmlns="`)
		b.WriteString(wsuNS)
		b.WriteString(`">`)
		xmlEscape(&b, created)
		b.WriteString(`</Created>`)
	}
	b.WriteString(`</UsernameToken></Security>`)
	return b.String()
}

func mustUnderstand(prefix, soapNS string) string {
	if prefix != "" {
		return prefix + `:mustUnderstand="1"`
	}
	if soapNS == "" {
		soapNS = soap12NS
	}
	return `xmlns:s="` + soapNS + `" s:mustUnderstand="1"`
}

func xmlEscape(b *strings.Builder, s string) {
	xml.EscapeText(b, []byte(s))
}

func basicValue(username, password string) string {
	raw := username + ":" + password
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(raw))
}
