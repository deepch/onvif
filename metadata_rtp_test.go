package onvif

import (
	"bytes"
	"compress/gzip"
	"errors"
	"github.com/deepch/onvif/internal/soap"
	"testing"
)

func TestMetadataAssembly(t *testing.T) {
	raw := []byte("<MetadataStream><Event/></MetadataStream>")
	var a MetadataAssembler
	if doc, e := a.Push(65535, false, raw[:10]); e != nil || doc != nil {
		t.Fatal(doc, e)
	}
	if doc, e := a.Push(0, true, raw[10:]); e != nil || doc.Raw != string(raw) {
		t.Fatal(doc, e)
	}
	if _, e := a.Push(2, false, raw); !errors.Is(e, ErrMetadataGap) {
		t.Fatal(e)
	}
	if doc, e := a.Push(3, true, raw); doc != nil || e != nil {
		t.Fatal(doc, e)
	}
	for i, data := range [][]byte{raw, make([]byte, soap.MaxDocumentBytes+1)} {
		var buf bytes.Buffer
		z := gzip.NewWriter(&buf)
		z.Write(data)
		z.Close()
		doc, e := a.Push(uint16(4+i), true, buf.Bytes())
		if i == 0 && (e != nil || doc.Raw != string(raw)) || i == 1 && !errors.Is(e, soap.ErrDocumentTooLarge) {
			t.Fatal(doc, e)
		}
	}
	if _, e := a.Push(6, true, raw); e != nil {
		t.Fatal(e)
	}
}
