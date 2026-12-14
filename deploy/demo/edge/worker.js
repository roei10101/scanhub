// Public entry point of the scanhub demo.
//
// The API runs on a host with no open ports. This Worker receives the
// request on scanhub.roeiduenyas.dev and forwards it through a Workers VPC service,
// which reaches the API over the host's Cloudflare Tunnel.
//
// It also tells the API who the caller is: the X-Real-IP it sets is the
// only client address the API trusts for rate limiting, so any value the
// caller sent is replaced.

// The VPC service decides where requests go (127.0.0.1:18080 on the
// demo host); the host here only fills in the Host header.
const UPSTREAM = "http://scanhub-api";

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    const headers = new Headers(request.headers);
    headers.set("X-Real-IP", request.headers.get("CF-Connecting-IP") ?? "");
    headers.delete("X-Forwarded-For");

    try {
      return await env.SCANHUB.fetch(UPSTREAM + url.pathname + url.search, {
        method: request.method,
        headers,
        body: request.body,
        redirect: "manual",
      });
    } catch (err) {
      console.error("upstream unreachable", err);
      return new Response(
        JSON.stringify({
          type: "about:blank",
          title: "Bad Gateway",
          status: 502,
          detail: "the demo backend is unreachable, please try again shortly",
        }),
        { status: 502, headers: { "Content-Type": "application/problem+json" } },
      );
    }
  },
};
