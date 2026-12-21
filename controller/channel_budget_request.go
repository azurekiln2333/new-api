package controller

import "net/http"

// channelCapacityBaseRequestKey carries the transport request (the request as
// it was received, without the attempt's capacity lease bound to its context).
// A budget rejection inside an attempt releases the attempt's lease and admits
// a replacement Key on a fresh context; that base request is the only request
// whose context survives the release.
type channelCapacityBaseRequestKey struct{}

func channelCapacityBaseRequest(r *http.Request) *http.Request {
	if r == nil {
		return nil
	}
	if base, ok := r.Context().Value(channelCapacityBaseRequestKey{}).(*http.Request); ok && base != nil {
		return base
	}
	return r
}
