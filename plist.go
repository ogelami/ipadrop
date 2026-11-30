package main

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"unicode/utf16"
)

// parsePlist returns the top-level string values of an XML or binary plist dict.
func parsePlist(b []byte) (map[string]string, error) {
	if bytes.HasPrefix(b, []byte("bplist00")) {
		return parseBinary(b)
	}
	return parseXML(b)
}

func parseXML(b []byte) (map[string]string, error) {
	d := xml.NewDecoder(bytes.NewReader(b))
	out := map[string]string{}
	depth, key, inKey := 0, "", false
	for {
		tok, err := d.Token()
		if err != nil {
			if len(out) > 0 {
				return out, nil
			}
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth == 3 && t.Name.Local == "key" { // plist > dict > key
				inKey = true
			} else if depth == 3 && t.Name.Local == "string" && key != "" {
				var s string
				d.DecodeElement(&s, &t)
				out[key], key = s, ""
				depth--
			}
		case xml.CharData:
			if inKey {
				key += string(t)
			}
		case xml.EndElement:
			if inKey && t.Name.Local == "key" {
				inKey = false
			} else if depth == 3 {
				key = "" // non-string value: drop the key
			}
			depth--
		}
	}
}

func parseBinary(b []byte) (map[string]string, error) {
	if len(b) < 40 {
		return nil, errors.New("short bplist")
	}
	t := b[len(b)-32:]
	offSize, refSize := int(t[6]), int(t[7])
	num := binary.BigEndian.Uint64(t[8:16])
	top := binary.BigEndian.Uint64(t[16:24])
	tableOff := binary.BigEndian.Uint64(t[24:32])
	be := func(p, n int) (uint64, bool) {
		if p < 0 || n < 1 || n > 8 || p+n > len(b) {
			return 0, false
		}
		var v uint64
		for _, c := range b[p : p+n] {
			v = v<<8 | uint64(c)
		}
		return v, true
	}
	offset := func(i uint64) (int, bool) {
		if i >= num {
			return 0, false
		}
		v, ok := be(int(tableOff)+int(i)*offSize, offSize)
		return int(v), ok && int(v) < len(b)
	}
	// header returns type, length and the position of the payload.
	header := func(p int) (typ byte, n, start int, ok bool) {
		m := b[p]
		typ, n, start = m>>4, int(m&0xF), p+1
		if n == 0xF && (typ == 0x5 || typ == 0x6 || typ == 0xD || typ == 0xA || typ == 0x4) {
			if start >= len(b) {
				return 0, 0, 0, false
			}
			sz := 1 << (b[start] & 0xF)
			v, ok := be(start+1, sz)
			if !ok {
				return 0, 0, 0, false
			}
			n, start = int(v), start+1+sz
		}
		return typ, n, start, true
	}
	str := func(i uint64) (string, bool) {
		p, ok := offset(i)
		if !ok {
			return "", false
		}
		typ, n, s, ok := header(p)
		switch {
		case !ok:
		case typ == 0x5 && s+n <= len(b):
			return string(b[s : s+n]), true
		case typ == 0x6 && s+2*n <= len(b):
			u := make([]uint16, n)
			for k := range u {
				u[k] = binary.BigEndian.Uint16(b[s+2*k:])
			}
			return string(utf16.Decode(u)), true
		}
		return "", false
	}

	p, ok := offset(top)
	if !ok {
		return nil, errors.New("bad bplist")
	}
	typ, n, s, ok := header(p)
	if !ok || typ != 0xD {
		return nil, errors.New("bplist root is not a dict")
	}
	out := map[string]string{}
	for k := 0; k < n; k++ {
		kr, ok1 := be(s+k*refSize, refSize)
		vr, ok2 := be(s+(n+k)*refSize, refSize)
		if !ok1 || !ok2 {
			break
		}
		key, ok1 := str(kr)
		val, ok2 := str(vr)
		if ok1 && ok2 {
			out[key] = val
		}
	}
	return out, nil
}
