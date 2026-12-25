package talk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/journal/server-go/enroll"
	"github.com/journal/server-go/media"
	"github.com/journal/server-go/peers"
)

// The API a Talk server uses, with its certificate but for enroll:
//
//	POST   /talk/enroll          EnrollRequest → Enrolled; anonymous, rate limited
//	POST   /talk/renew           {csr} → Enrolled; the old certificate works until the new is used
//	GET    /talk/status          Status
//	DELETE /talk/link            disconnects; what was delivered stays
//	POST   /talk/files           media.TalkFile → Started
//	PUT    /talk/files/{sha256}  a piece, as PUT /upload/{sha256}: 200 more expected, 201 kept
//	GET    /talk/files/{sha256}  a file Talk delivered (or the original that took its place), with Range

// EnrollRequest is what a Talk server sends with an invite's code.
type EnrollRequest struct {
	Code string `json:"code"`
	CSR  []byte `json:"csr"` // PKCS#10, DER
	// The Talk account, for its owner to know it by in Journal.
	Name string `json:"name,omitempty"`
}

// Enrolled is the answer: the user whose data folder it is, the certificate (DER), and how to find this server when its
// address changes.
type Enrolled struct {
	Owner       string           `json:"owner"`
	Certificate []byte           `json:"certificate"`
	ExpiresAt   time.Time        `json:"expiresAt"`
	Discovery   *peers.Discovery `json:"discovery,omitempty"`
}

// Status is how the link is.
type Status struct {
	Owner string `json:"owner"`
	// Files here that were in Talk messages.
	Files     int              `json:"files"`
	FreeBytes *int64           `json:"freeBytes,omitempty"`
	ExpiresAt time.Time        `json:"expiresAt"`
	Discovery *peers.Discovery `json:"discovery,omitempty"`
}

// Started answers a file named: it is kept (Kept), or its bytes are wanted from Offset, or it is refused.
type Started struct {
	Kept      bool   `json:"kept"`
	Offset    int64  `json:"offset"`
	ChunkSize int64  `json:"chunkSize,omitempty"`
	Rejected  string `json:"rejected,omitempty"`
}

// Error codes in an error answer's JSON, as the peer API's.
const (
	CodeInvalidFile = "INVALID_FILE"
	CodeNoUpload    = "NO_UPLOAD"
)

// HeaderSha256 names the file that answers GET /talk/files/{sha256}: not the one asked for when an original took its
// place.
const HeaderSha256 = peers.HeaderSha256

// maxName is the longest name a Talk account may give itself.
const maxName = 64

// Host answers the users' Talk servers.
type Host struct {
	Registry *Registry
	// Where this server is, for the Talk server to find it again.
	Discovery func() peers.Discovery
	// Kept is told of each file placed, so the indexes read it.
	Kept func()

	issuer  *enroll.Issuer
	library *media.Library
	codes   *enroll.CodeStore
	limiter *enroll.Limiter
	now     func() time.Time
}

func NewHost(registry *Registry, issuer *enroll.Issuer, library *media.Library, now func() time.Time) *Host {
	return &Host{Registry: registry, issuer: issuer, library: library, codes: enroll.NewCodeStore(now),
		limiter: enroll.NewLimiter(now), now: now}
}

// Invite makes a one-time code that lets one Talk server into owner's data folder, valid enroll.CodeTTL.
func (h *Host) Invite(owner string) (code string, expires time.Time, err error) {
	if h.library.Store(owner) == nil {
		return "", time.Time{}, fmt.Errorf("%s has no data folder", owner)
	}
	code, expires = h.codes.Create(owner)
	return code, expires, nil
}

func (h *Host) discovery() *peers.Discovery {
	if h.Discovery == nil {
		return nil
	}
	d := h.Discovery()
	return &d
}

func (h *Host) serveEnroll(w http.ResponseWriter, r *http.Request) {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		ip = r.RemoteAddr
	}
	if !h.limiter.Allow(ip) {
		answerError(w, http.StatusTooManyRequests, peers.CodeRateLimited, "too many wrong codes; try again in a minute")
		return
	}
	var req EnrollRequest
	if !readJSON(w, r, &req) {
		return
	}
	csr, err := enroll.ParseDeviceCSR(req.CSR)
	if err != nil {
		answerError(w, http.StatusBadRequest, peers.CodeInvalidCSR, err.Error())
		return
	}
	name := strings.TrimSpace(req.Name)
	if len(name) > maxName || strings.ContainsFunc(name, unicode.IsControl) {
		answerError(w, http.StatusBadRequest, peers.CodeInvalidCSR, "the name is too long")
		return
	}
	pending, ok := h.codes.Redeem(req.Code)
	if !ok {
		h.limiter.Fail(ip)
		answerError(w, http.StatusForbidden, peers.CodeInvalidCode, "the code is wrong, used or expired")
		return
	}
	cert, err := h.issuer.IssueTalk(csr, pending.User)
	if err != nil {
		serverError(w, err)
		return
	}
	link := Link{Owner: pending.User, Name: name, Serial: enroll.SerialString(cert.SerialNumber), AddedAt: h.now().UTC(),
		ExpiresAt: cert.NotAfter.UTC()}
	if err := h.Registry.add(link); err != nil {
		serverError(w, err)
		return
	}
	log.Printf("User %s connected their Talk account (%q) from %s", link.Owner, name, r.RemoteAddr)
	writeJSON(w, http.StatusOK, Enrolled{Owner: link.Owner, Certificate: cert.Raw, ExpiresAt: link.ExpiresAt, Discovery: h.discovery()})
}

// linkOf is the request's link: a Talk certificate the registry knows and hasn't revoked.
func (h *Host) linkOf(r *http.Request) (Link, bool) {
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		return Link{}, false
	}
	cert := r.TLS.PeerCertificates[0]
	if !enroll.IsTalk(cert) {
		return Link{}, false
	}
	serial := enroll.SerialString(cert.SerialNumber)
	link, ok := h.Registry.bySerial(serial)
	if !ok || link.Owner != enroll.PeerOwner(cert) {
		return Link{}, false
	}
	if link.PreviousSerial != "" && serial == link.Serial {
		if err := h.Registry.used(serial); err != nil {
			log.Printf("Talk of %s: %v", link.Owner, err)
		}
	}
	return link, true
}

func (h *Host) handler(serve func(h *Host, link Link, store *media.Store, w http.ResponseWriter, r *http.Request)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		link, ok := h.linkOf(r)
		if !ok {
			log.Printf("Talk API refused from %s (%s %s): no Talk certificate, or disconnected", r.RemoteAddr, r.Method, r.URL.Path)
			http.Error(w, "a connected Talk account's certificate is required", http.StatusUnauthorized)
			return
		}
		store := h.library.Store(link.Owner)
		if store == nil {
			http.Error(w, "no data folder is configured for this user", http.StatusNotFound)
			return
		}
		serve(h, link, store, w, r)
	})
}

func serveRenew(h *Host, link Link, _ *media.Store, w http.ResponseWriter, r *http.Request) {
	var req EnrollRequest
	if !readJSON(w, r, &req) {
		return
	}
	csr, err := enroll.ParseDeviceCSR(req.CSR)
	if err != nil {
		answerError(w, http.StatusBadRequest, peers.CodeInvalidCSR, err.Error())
		return
	}
	cert, err := h.issuer.IssueTalk(csr, link.Owner)
	if err == nil {
		err = h.Registry.renewed(link.Serial, enroll.SerialString(cert.SerialNumber), cert.NotAfter.UTC())
	}
	if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, Enrolled{Owner: link.Owner, Certificate: cert.Raw, ExpiresAt: cert.NotAfter.UTC(), Discovery: h.discovery()})
}

func serveStatus(h *Host, link Link, store *media.Store, w http.ResponseWriter, r *http.Request) {
	status := Status{Owner: link.Owner, ExpiresAt: link.ExpiresAt, Discovery: h.discovery()}
	status.Files, _ = store.TalkUsage()
	if free, err := media.FreeBytes(store.Root()); err == nil {
		n := int64(min(free, 1<<62))
		status.FreeBytes = &n
	}
	writeJSON(w, http.StatusOK, status)
}

func serveDisconnect(h *Host, link Link, _ *media.Store, w http.ResponseWriter, r *http.Request) {
	if err := h.Registry.Revoke(link.Owner, h.now()); err != nil && !errors.Is(err, ErrNotLinked) {
		serverError(w, err)
		return
	}
	log.Printf("The Talk account of %s disconnected", link.Owner)
	w.WriteHeader(http.StatusNoContent)
}

func serveStart(h *Host, link Link, store *media.Store, w http.ResponseWriter, r *http.Request) {
	var file media.TalkFile
	if !readJSON(w, r, &file) {
		return
	}
	result, err := store.StartTalk(file)
	if invalid, ok := errors.AsType[*media.InvalidRequestError](err); ok {
		answerError(w, http.StatusBadRequest, CodeInvalidFile, invalid.Reason)
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	switch {
	case result.Item != nil:
		writeJSON(w, http.StatusOK, Started{Kept: true})
	case result.Rejected != "":
		writeJSON(w, http.StatusOK, Started{Rejected: string(result.Rejected)})
	default:
		writeJSON(w, http.StatusOK, Started{Offset: result.Upload.Offset, ChunkSize: media.ChunkSize})
	}
}

func servePiece(h *Host, link Link, store *media.Store, w http.ResponseWriter, r *http.Request) {
	media.ServeChunk(w, r, store.WriteTalkChunk, func(item *media.Item) {
		log.Printf("Talk of %s: kept %s", link.Owner, item.Path)
		if h.Kept != nil {
			h.Kept()
		}
	})
}

func serveFile(h *Host, link Link, store *media.Store, w http.ResponseWriter, r *http.Request) {
	item, ok := store.TalkItem(r.PathValue("sha256"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	file, err := store.Open(item)
	if err != nil {
		serverError(w, err)
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", item.Sidecar.Facts.MimeType)
	w.Header().Set(HeaderSha256, item.Sha256())
	http.ServeContent(w, r, path.Base(item.Path), item.Sidecar.Facts.UploadedAt, file)
}

func readJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 256<<10)).Decode(into); err != nil {
		answerError(w, http.StatusBadRequest, CodeInvalidFile, "not the JSON expected: "+err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	data, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(status)
	w.Write(data)
}

func answerError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": code, "message": message})
}

func serverError(w http.ResponseWriter, err error) {
	log.Printf("Talk API: %v", err)
	answerError(w, http.StatusInternalServerError, "", "the server couldn't do it")
}

// Mount adds the Talk API to mux (the server's, beside the devices' routes).
func (h *Host) Mount(mux *http.ServeMux) {
	mux.HandleFunc("POST /talk/enroll", h.serveEnroll)
	mux.Handle("POST /talk/renew", h.handler(serveRenew))
	mux.Handle("GET /talk/status", h.handler(serveStatus))
	mux.Handle("DELETE /talk/link", h.handler(serveDisconnect))
	mux.Handle("POST /talk/files", h.handler(serveStart))
	mux.Handle("PUT /talk/files/{sha256}", h.handler(servePiece))
	mux.Handle("GET /talk/files/{sha256}", h.handler(serveFile))
}
