package apicache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type Store interface {
	ReadAPIResponse(context.Context, string) ([]byte, time.Time, error)
	WriteAPIResponse(context.Context, string, string, []byte, time.Time, time.Time) error
}

type Policy struct {
	Provider string
	Expires  time.Time
	MaxBytes int64
	Valid    func([]byte) bool
}

type Response struct {
	Status     int
	Body       []byte
	ReceivedAt time.Time
}

// Fetch reuses successful JSON responses. Cache failures never block an upstream request.
func Fetch(client *http.Client, store Store, req *http.Request, requestBody []byte, policy Policy) (Response, error) {
	ctx := req.Context()
	var key string
	if store != nil && policy.Expires.After(time.Now()) {
		hash := sha256.New()
		_, _ = io.WriteString(hash, policy.Provider+"\x00"+req.Method+"\x00"+req.URL.String()+"\x00")
		_, _ = hash.Write(requestBody)
		key = hex.EncodeToString(hash.Sum(nil))

		lookup, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		body, received, err := store.ReadAPIResponse(lookup, key)
		cancel()
		if err == nil && valid(body, policy) {
			return Response{Status: http.StatusOK, Body: body, ReceivedAt: received}, nil
		}
	}

	upstream, err := client.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer upstream.Body.Close()
	body, err := io.ReadAll(io.LimitReader(upstream.Body, policy.MaxBytes+1))
	if err != nil {
		return Response{}, err
	}
	if int64(len(body)) > policy.MaxBytes {
		return Response{}, errors.New("upstream response exceeds size limit")
	}
	received := time.Now().UTC()
	expires := expiration(policy.Expires, received, upstream.Header)
	if key != "" && upstream.StatusCode == http.StatusOK && expires.After(received) && valid(body, policy) {
		save, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		_ = store.WriteAPIResponse(save, key, policy.Provider, body, received, expires)
		cancel()
	}
	return Response{Status: upstream.StatusCode, Body: body, ReceivedAt: received}, nil
}

func valid(body []byte, policy Policy) bool {
	return int64(len(body)) <= policy.MaxBytes && json.Valid(body) &&
		(policy.Valid == nil || policy.Valid(body))
}

func expiration(expires, received time.Time, headers http.Header) time.Time {
	for _, line := range headers.Values("Cache-Control") {
		for _, directive := range strings.Split(line, ",") {
			name, value, _ := strings.Cut(strings.ToLower(strings.TrimSpace(directive)), "=")
			switch name {
			case "no-store", "no-cache", "private":
				return time.Time{}
			case "max-age", "s-maxage":
				seconds, err := strconv.Atoi(strings.Trim(value, `"`))
				if err != nil || seconds < 0 {
					return time.Time{}
				}
				if age, err := strconv.Atoi(headers.Get("Age")); err == nil && age > 0 {
					seconds = max(0, seconds-age)
				}
				if seconds <= 86400 {
					expires = minTime(expires, received.Add(time.Duration(seconds)*time.Second))
				}
			}
		}
	}
	return expires
}

func minTime(first, second time.Time) time.Time {
	if second.Before(first) {
		return second
	}
	return first
}
