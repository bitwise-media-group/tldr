// Copyright 2026 BitWise Media Group Ltd
// SPDX-License-Identifier: MIT

// Package blobtest wraps a bucket for benchmarks and cost models: it counts
// every call that reaches the backend, by the class GCS and S3 bill it in,
// and can make each call take as long as a cloud bucket's would.
//
// Billing classes (GCS Standard; S3 Standard prices the same split):
//
//	Class A  List, Write, Copy    objects.list/insert/copy; S3 LIST, PUT, COPY
//	Class B  Attributes, Read     objects.get (metadata or media); S3 HEAD, GET
//	free     Delete               objects.delete; S3 DELETE
//
// Exists is an Attributes call and ReadAll a Read, so they count as such.
package blobtest

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"gocloud.dev/blob"
	"gocloud.dev/blob/driver"
	"gocloud.dev/gcerrors"
)

// Op is one kind of backend call.
type Op int

// The calls a bucket makes of its backend.
const (
	List Op = iota
	Attributes
	Read
	Write
	Copy
	Delete
	numOps
)

var opNames = [numOps]string{"list", "attributes", "read", "write", "copy", "delete"}

func (o Op) String() string { return opNames[o] }

// Class is the billing class of an Op.
func (o Op) Class() string {
	switch o {
	case List, Write, Copy:
		return "A"
	case Attributes, Read:
		return "B"
	}
	return "free"
}

// Ops lists every Op.
func Ops() []Op {
	out := make([]Op, numOps)
	for i := range out {
		out[i] = Op(i)
	}
	return out
}

// Counts is a snapshot of calls by Op.
type Counts [numOps]int64

// ClassA is the Class A calls.
func (c Counts) ClassA() int64 { return c[List] + c[Write] + c[Copy] }

// ClassB is the Class B calls.
func (c Counts) ClassB() int64 { return c[Attributes] + c[Read] }

// Total is every call.
func (c Counts) Total() int64 {
	var n int64
	for _, v := range c {
		n += v
	}
	return n
}

// Sub is c minus d.
func (c Counts) Sub(d Counts) Counts {
	for i := range c {
		c[i] -= d[i]
	}
	return c
}

func (c Counts) String() string {
	return fmt.Sprintf("A=%d (list %d, write %d) B=%d (attributes %d, read %d) delete=%d",
		c.ClassA(), c[List], c[Write], c.ClassB(), c[Attributes], c[Read], c[Delete])
}

// Counter counts the calls of a wrapped bucket. Safe for concurrent use.
type Counter struct {
	n [numOps]atomic.Int64
}

// Snapshot returns the counts so far.
func (c *Counter) Snapshot() Counts {
	var out Counts
	for i := range out {
		out[i] = c.n[i].Load()
	}
	return out
}

// Reset zeroes the counts.
func (c *Counter) Reset() {
	for i := range c.n {
		c.n[i].Store(0)
	}
}

// Options configures Wrap.
type Options struct {
	// Latency, when set, is how long each call takes before it reaches the
	// inner bucket (a time to first byte: reads stream at memory speed).
	Latency func(Op) time.Duration
}

// Wrap returns a bucket that passes every call to inner, counting it, and
// the Counter. Closing the returned bucket closes inner.
func Wrap(inner *blob.Bucket, o Options) (*blob.Bucket, *Counter) {
	c := &Counter{}
	return blob.NewBucket(&bucket{inner: inner, c: c, latency: o.Latency}), c
}

// Fixed is a Latency of d for every call.
func Fixed(d time.Duration) func(Op) time.Duration {
	return func(Op) time.Duration { return d }
}

type bucket struct {
	inner   *blob.Bucket
	c       *Counter
	latency func(Op) time.Duration
}

var _ driver.Bucket = (*bucket)(nil)

func (b *bucket) call(ctx context.Context, op Op) error {
	b.c.n[op].Add(1)
	if b.latency == nil {
		return nil
	}
	d := b.latency(op)
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *bucket) ErrorCode(err error) gcerrors.ErrorCode {
	if errors.Is(err, context.Canceled) {
		return gcerrors.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return gcerrors.DeadlineExceeded
	}
	return gcerrors.Code(err)
}

func (b *bucket) As(any) bool             { return false }
func (b *bucket) ErrorAs(error, any) bool { return false }

func (b *bucket) Attributes(ctx context.Context, key string) (*driver.Attributes, error) {
	if err := b.call(ctx, Attributes); err != nil {
		return nil, err
	}
	a, err := b.inner.Attributes(ctx, key)
	if err != nil {
		return nil, err
	}
	return &driver.Attributes{
		CacheControl: a.CacheControl, ContentDisposition: a.ContentDisposition,
		ContentEncoding: a.ContentEncoding, ContentLanguage: a.ContentLanguage,
		ContentType: a.ContentType, Metadata: a.Metadata,
		CreateTime: a.CreateTime, ModTime: a.ModTime, Size: a.Size, MD5: a.MD5, ETag: a.ETag,
	}, nil
}

func (b *bucket) ListPaged(ctx context.Context, opts *driver.ListOptions) (*driver.ListPage, error) {
	if err := b.call(ctx, List); err != nil {
		return nil, err
	}
	token := opts.PageToken
	if len(token) == 0 {
		token = blob.FirstPageToken
	}
	// 0 is the backend's default page, 1000 on GCS and S3 alike: a bucket of
	// 1000 sites lists in one call, as it would in the cloud.
	size := opts.PageSize
	if size <= 0 {
		size = 1000
	}
	objs, next, err := b.inner.ListPage(ctx, token, size,
		&blob.ListOptions{Prefix: opts.Prefix, Delimiter: opts.Delimiter})
	if err != nil {
		return nil, err
	}
	page := &driver.ListPage{Objects: make([]*driver.ListObject, len(objs)), NextPageToken: next}
	for i, o := range objs {
		page.Objects[i] = &driver.ListObject{Key: o.Key, ModTime: o.ModTime, Size: o.Size, MD5: o.MD5, IsDir: o.IsDir}
	}
	return page, nil
}

func (b *bucket) NewRangeReader(ctx context.Context, key string, offset, length int64,
	_ *driver.ReaderOptions) (driver.Reader, error) {
	if err := b.call(ctx, Read); err != nil {
		return nil, err
	}
	r, err := b.inner.NewRangeReader(ctx, key, offset, length, nil)
	if err != nil {
		return nil, err
	}
	return reader{r}, nil
}

type reader struct{ r *blob.Reader }

func (r reader) Read(p []byte) (int, error) { return r.r.Read(p) }
func (r reader) Close() error               { return r.r.Close() }
func (r reader) As(any) bool                { return false }
func (r reader) Attributes() *driver.ReaderAttributes {
	return &driver.ReaderAttributes{ContentType: r.r.ContentType(), ModTime: r.r.ModTime(), Size: r.r.Size()}
}

func (b *bucket) NewTypedWriter(ctx context.Context, key, contentType string,
	opts *driver.WriterOptions) (driver.Writer, error) {
	if err := b.call(ctx, Write); err != nil {
		return nil, err
	}
	return b.inner.NewWriter(ctx, key, &blob.WriterOptions{
		ContentType: contentType, CacheControl: opts.CacheControl,
		ContentDisposition: opts.ContentDisposition, ContentEncoding: opts.ContentEncoding,
		ContentLanguage: opts.ContentLanguage, Metadata: opts.Metadata, ContentMD5: opts.ContentMD5,
		IfNotExist: opts.IfNotExist, DisableContentTypeDetection: true,
	})
}

func (b *bucket) Copy(ctx context.Context, dst, src string, _ *driver.CopyOptions) error {
	if err := b.call(ctx, Copy); err != nil {
		return err
	}
	return b.inner.Copy(ctx, dst, src, nil)
}

func (b *bucket) Delete(ctx context.Context, key string, _ *driver.DeleteOptions) error {
	if err := b.call(ctx, Delete); err != nil {
		return err
	}
	return b.inner.Delete(ctx, key)
}

func (b *bucket) SignedURL(context.Context, string, *driver.SignedURLOptions) (string, error) {
	return "", errors.New("blobtest: signed URLs are not supported")
}

func (b *bucket) Close() error { return b.inner.Close() }
