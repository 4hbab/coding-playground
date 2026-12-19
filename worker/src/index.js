// ===================================================================
// PyPlayground Worker — the public entry point
// ===================================================================
// Visitors reach https://pyplayground.<subdomain>.workers.dev. This Worker
// forwards every request to the Go app through a Workers VPC service, which
// travels over a Cloudflare Tunnel to the host (cloudflared → 127.0.0.1:8080).
// The host has no ports open to the internet.
//
// The app rate-limits by visitor IP and trusts exactly one header for it,
// X-Client-IP (see CLIENT_IP_HEADER). This Worker is what makes that safe: it
// removes every IP header the visitor sent and sets X-Client-IP itself from
// CF-Connecting-IP, which Cloudflare fills in and visitors can't forge.
//
// OFFLINE COPIES OF SHARED SNIPPETS
// The app runs on a Mac that isn't always on, but a shared link should keep
// working. For shared pages (/s/…, /embed/…) and the static files they need,
// the Worker still asks the app first, every time, and stores each good answer
// in the Workers Cache. Only when the app can't be reached does it serve the
// stored copy. So while the app is up nobody sees anything stale, and turning
// off sharing takes effect at once (the app's 404 also deletes the copy).
//
// Limits: the cache belongs to one Cloudflare location, so a copy exists only
// where someone opened the page recently, and for at most OFFLINE_COPY_SECONDS.
// A link revoked while the app is off can be served from such a copy until then.
// ===================================================================

// Headers a visitor could send to claim a different IP.
const CLIENT_IP_HEADERS = ['x-client-ip', 'x-forwarded-for', 'x-real-ip', 'true-client-ip', 'forwarded'];

// The VPC service decides where requests go; this origin only sets the Host header.
const APP_ORIGIN = 'http://127.0.0.1:8080';

// How long a stored copy can stand in for the app.
export const OFFLINE_COPY_SECONDS = 24 * 60 * 60;

// Shared pages, by share ID (12 base62 characters), and static files.
const SHARED_PAGE = /^\/(s|embed)\/[0-9A-Za-z]{12}$/;

/**
 * Whether the Worker keeps an offline copy of this request's response.
 * @param {Request} request
 */
export function hasOfflineCopy(request) {
    if (request.method !== 'GET') return false;
    const { pathname } = new URL(request.url);
    return SHARED_PAGE.test(pathname) || pathname.startsWith('/static/');
}

/** The cache key: the URL alone, so no visitor's cookies or headers are involved. */
function cacheKey(request) {
    return new Request(request.url, { method: 'GET' });
}

/**
 * Keep the stored copy in step with the app's answer: replace it after a 200,
 * remove it after a 404 (deleted, or sharing turned off), leave it otherwise.
 */
async function updateOfflineCopy(cache, key, response) {
    if (response.status === 404) {
        await cache.delete(key);
        return;
    }
    if (response.status !== 200) return;

    const headers = new Headers(response.headers);
    headers.delete('set-cookie'); // never store anything tied to one visitor
    headers.set('cache-control', `public, max-age=${OFFLINE_COPY_SECONDS}`);
    await cache.put(key, new Response(response.body, { status: 200, headers }));
}

/** A stored copy, marked as such and kept out of the browser's own cache. */
function asOfflineCopy(copy) {
    const headers = new Headers(copy.headers);
    headers.set('cache-control', 'no-store');
    headers.set('x-pyplayground-offline-copy', '1');
    return new Response(copy.body, { status: copy.status, headers });
}

function offlineResponse() {
    return new Response('PyPlayground is offline right now. Please try again in a few minutes.\n', {
        status: 503,
        headers: { 'content-type': 'text/plain; charset=utf-8', 'retry-after': '120' },
    });
}

/**
 * Build the request sent to the app from the visitor's request.
 * @param {Request} request
 * @returns {Request}
 */
export function toAppRequest(request) {
    const url = new URL(request.url);

    const headers = new Headers(request.headers);
    for (const name of CLIENT_IP_HEADERS) headers.delete(name);
    const visitorIP = request.headers.get('cf-connecting-ip');
    if (visitorIP) headers.set('x-client-ip', visitorIP);

    return new Request(APP_ORIGIN + url.pathname + url.search, {
        method: request.method,
        headers,
        body: request.body,
        // Pass the app's redirects (e.g. to GitHub for sign-in) back to the browser
        // instead of following them here.
        redirect: 'manual',
        duplex: 'half', // required by the fetch spec for streamed request bodies
    });
}

export default {
    async fetch(request, env, ctx) {
        const cache = hasOfflineCopy(request) ? caches.default : null;

        let response = null;
        try {
            response = await env.APP.fetch(toAppRequest(request));
        } catch (err) {
            // The tunnel is down (e.g. the host is asleep or docker compose is stopped)
            console.error('app unreachable:', err);
        }

        // The app answered (5xx means the tunnel is up but the app isn't).
        if (response && response.status < 500) {
            if (cache) {
                const key = cacheKey(request);
                ctx.waitUntil(updateOfflineCopy(cache, key, response.clone()).catch((err) => {
                    console.error('offline copy not updated:', err);
                }));
            }
            return response;
        }

        if (cache) {
            const copy = await cache.match(cacheKey(request));
            if (copy) return asOfflineCopy(copy);
        }
        return response ?? offlineResponse();
    },
};
