package httpapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"strconv"
	"strings"
	"time"
)

// ContentCoding identifies the identity or gzip representation selected for a response.
type ContentCoding string

const (
	Identity ContentCoding = "identity"
	Gzip     ContentCoding = "gzip"
)

// NegotiateCoding selects identity or deterministic gzip.
func NegotiateCoding(acceptEncoding string) (ContentCoding, bool) {
	// Missing coding preferences select uncompressed bytes without consulting wildcard or quality rules.
	if strings.TrimSpace(acceptEncoding) == "" {
		return Identity, true
	}
	qualities := parseCodingQualities(acceptEncoding)
	// An explicit gzip quality overrides wildcard preferences; identity has its own implicit acceptance rules.
	gzipQuality, gzipSpecified := qualities["gzip"]
	if !gzipSpecified {
		gzipQuality, gzipSpecified = qualities["*"]
	}
	identity, identitySpecified := qualities["identity"]
	if !identitySpecified {
		// Identity remains acceptable unless identity, or all unspecified
		// codings through a zero-quality wildcard, explicitly excludes it.
		if wildcard, found := qualities["*"]; found && wildcard == 0 {
			identity = 0
		} else if gzipSpecified && gzipQuality > 0 {
			// Prefer a requested supported coding when identity is implicit.
			identity = -1
		} else {
			identity = 1
		}
	}
	// Prefer identity on positive ties and reject the request when neither supported representation is acceptable.
	if gzipQuality > identity && gzipQuality > 0 {
		return Gzip, true
	}
	if identity > 0 {
		return Identity, true
	}
	return "", false
}

// parseCodingQualities retains the highest quality for each coding and treats invalid quality values as unacceptable.
func parseCodingQualities(header string) map[string]float64 {
	// Normalize coding names and collect quality values independently for each comma-separated preference.
	qualities := make(map[string]float64)
	for _, item := range strings.Split(header, ",") {
		fields := strings.Split(strings.TrimSpace(item), ";")
		if len(fields) == 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(fields[0]))
		if name == "" {
			continue
		}
		q := 1.0
		for _, field := range fields[1:] {
			field = strings.TrimSpace(field)
			if strings.HasPrefix(strings.ToLower(field), "q=") {
				value, err := strconv.ParseFloat(field[2:], 64)
				if err != nil || value < 0 || value > 1 {
					q = 0
				} else {
					q = value
				}
			}
		}
		// Repeated coding entries retain their highest parsed quality rather than depending on field order.
		if previous, found := qualities[name]; !found || q > previous {
			qualities[name] = q
		}
	}
	return qualities
}

// EncodeRepresentation returns either identity bytes or a deterministic RFC 1952 stream.
func EncodeRepresentation(identity []byte, coding ContentCoding) ([]byte, error) {
	// Supply an uncanceled context for callers that do not manage request-scoped cancellation.
	return EncodeRepresentationContext(context.Background(), identity, coding)
}

// EncodeRepresentationContext returns either identity bytes or a deterministic
// RFC 1952 stream. It checks cancellation between bounded write chunks.
func EncodeRepresentationContext(ctx context.Context, identity []byte, coding ContentCoding) ([]byte, error) {
	// Honor cancellation before copying identity bytes or allocating a compressor.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if coding == Identity {
		return append([]byte(nil), identity...), nil
	}
	// Build gzip completely in memory; partial streams never escape when cancellation or writing fails.
	var compressed bytes.Buffer
	writer, err := gzip.NewWriterLevel(&compressed, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	writer.ModTime = time.Unix(0, 0)
	// Fixed gzip metadata gives identical content identical encoded bytes and representation validators.
	writer.OS = 255
	// Check cancellation between bounded writes rather than compressing a large artifact in one uninterrupted call.
	for len(identity) > 0 {
		if err := ctx.Err(); err != nil {
			_ = writer.Close()
			return nil, err
		}
		count := min(len(identity), 32*1024)
		if _, err := writer.Write(identity[:count]); err != nil {
			_ = writer.Close()
			return nil, err
		}
		identity = identity[count:]
	}
	// Finalize the checksum and trailer before exposing the selected compressed representation.
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return compressed.Bytes(), nil
}

// decompress decodes a complete gzip response for exact-byte representation checks in package tests.
func decompress(data []byte) ([]byte, error) {
	// Decode the complete fixture stream and close the reader even when reading fails.
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer func() { _ = reader.Close() }()
	return io.ReadAll(reader)
}
