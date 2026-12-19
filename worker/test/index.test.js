// Run with: npm test (uses Node's built-in test runner, no extra dependencies)
import { test } from 'node:test';
import assert from 'node:assert/strict';
import worker, { toAppRequest, hasOfflineCopy, OFFLINE_COPY_SECONDS } from '../src/index.js';

const visitor = (init = {}, path = '/api/execute?x=1') =>
    new Request('https://pyplayground.example.workers.dev' + path, init);

test('keeps method, path, query and body', async () => {
    const req = toAppRequest(visitor({ method: 'POST', body: '{"code":"print(1)"}', headers: { 'content-type': 'application/json' } }));
    assert.equal(req.method, 'POST');
    assert.equal(new URL(req.url).pathname + new URL(req.url).search, '/api/execute?x=1');
    assert.equal(req.headers.get('content-type'), 'application/json');
    assert.equal(await req.text(), '{"code":"print(1)"}');
});

test('sets X-Client-IP from CF-Connecting-IP', () => {
    const req = toAppRequest(visitor({ headers: { 'cf-connecting-ip': '198.51.100.7' } }));
    assert.equal(req.headers.get('x-client-ip'), '198.51.100.7');
});

test('drops IP headers the visitor tried to forge', () => {
    const req = toAppRequest(visitor({
        headers: {
            'cf-connecting-ip': '198.51.100.7',
            'x-client-ip': '1.1.1.1',
            'x-forwarded-for': '1.1.1.1',
            'x-real-ip': '1.1.1.1',
            'true-client-ip': '1.1.1.1',
            forwarded: 'for=1.1.1.1',
        },
    }));
    assert.equal(req.headers.get('x-client-ip'), '198.51.100.7');
    for (const h of ['x-forwarded-for', 'x-real-ip', 'true-client-ip', 'forwarded']) {
        assert.equal(req.headers.get(h), null, `${h} must not reach the app`);
    }
});

test('a forged X-Client-IP never survives, even without CF-Connecting-IP', () => {
    const req = toAppRequest(visitor({ headers: { 'x-client-ip': '1.1.1.1' } }));
    assert.equal(req.headers.get('x-client-ip'), null);
});

test('keeps cookies so sign-in works', () => {
    const req = toAppRequest(visitor({ headers: { cookie: 'pyplayground_token=abc' } }));
    assert.equal(req.headers.get('cookie'), 'pyplayground_token=abc');
});

test("does not follow the app's redirects", () => {
    assert.equal(toAppRequest(visitor({}, '/auth/github/login')).redirect, 'manual');
});

test('returns the app response unchanged', async () => {
    const env = { APP: { fetch: async () => new Response('ok', { status: 201, headers: { 'set-cookie': 'a=b' } }) } };
    const res = await worker.fetch(visitor(), env);
    assert.equal(res.status, 201);
    assert.equal(res.headers.get('set-cookie'), 'a=b');
    assert.equal(await res.text(), 'ok');
});

test('answers 503 when the app is unreachable', async () => {
    const env = { APP: { fetch: async () => { throw new Error('tunnel down'); } } };
    const original = console.error;
    console.error = () => {}; // keep test output clean
    try {
        const res = await worker.fetch(visitor(), env);
        assert.equal(res.status, 503);
        assert.equal(res.headers.get('retry-after'), '120');
    } finally {
        console.error = original;
    }
});

// ---- Offline copies of shared pages ----------------------------------

// An in-memory stand-in for caches.default, keyed by URL.
function fakeCache() {
    const store = new Map();
    return {
        store,
        async match(req) {
            const hit = store.get(req.url);
            return hit ? hit.clone() : undefined;
        },
        async put(req, res) {
            store.set(req.url, new Response(await res.arrayBuffer(), { status: res.status, headers: res.headers }));
        },
        async delete(req) {
            return store.delete(req.url);
        },
    };
}

// Run the worker with a fake cache; waits for background work (ctx.waitUntil).
async function run(path, app, cache, init = {}) {
    globalThis.caches = { default: cache };
    const pending = [];
    const ctx = { waitUntil: (p) => pending.push(p) };
    const original = console.error;
    console.error = () => {};
    try {
        const res = await worker.fetch(visitor(init, path), { APP: { fetch: app } }, ctx);
        await Promise.all(pending);
        return res;
    } finally {
        console.error = original;
    }
}

const SHARE = '/s/Xb2kQ9fLr0aZ';
const up = (body = 'page', status = 200, headers = {}) => async () =>
    new Response(body, { status, headers: { 'content-type': 'text/html', ...headers } });
const down = async () => { throw new Error('tunnel down'); };

test('only shared pages and static files get offline copies', () => {
    for (const path of [SHARE, '/embed/Xb2kQ9fLr0aZ', '/embed/Xb2kQ9fLr0aZ?theme=light', '/static/css/style.css']) {
        assert.equal(hasOfflineCopy(visitor({}, path)), true, path);
    }
    for (const path of ['/', '/api/snippets', '/api/shared/Xb2kQ9fLr0aZ', '/s/short', '/s/Xb2kQ9fLr0aZ/x', '/auth/github/login']) {
        assert.equal(hasOfflineCopy(visitor({}, path)), false, path);
    }
    assert.equal(hasOfflineCopy(visitor({ method: 'POST' }, SHARE)), false, 'only GET');
});

test('while the app is up, its answer is served and a copy is stored', async () => {
    const cache = fakeCache();
    const res = await run(SHARE, up('fresh', 200, { 'set-cookie': 'a=b' }), cache);
    assert.equal(await res.text(), 'fresh');
    assert.equal(res.headers.get('x-pyplayground-offline-copy'), null);

    const stored = cache.store.get('https://pyplayground.example.workers.dev' + SHARE);
    assert.ok(stored, 'copy stored');
    assert.equal(stored.headers.get('set-cookie'), null, 'cookies are never stored');
    assert.equal(stored.headers.get('cache-control'), `public, max-age=${OFFLINE_COPY_SECONDS}`);
});

test('the app is asked first even when a copy exists', async () => {
    const cache = fakeCache();
    await run(SHARE, up('old'), cache);
    const res = await run(SHARE, up('new'), cache);
    assert.equal(await res.text(), 'new');
    assert.equal(await (await run(SHARE, down, cache)).text(), 'new', 'copy was refreshed');
});

test('when the app is unreachable, the stored copy is served', async () => {
    const cache = fakeCache();
    await run(SHARE, up('saved page', 200, { 'content-security-policy': "default-src 'none'" }), cache);

    const res = await run(SHARE, down, cache);
    assert.equal(res.status, 200);
    assert.equal(await res.text(), 'saved page');
    assert.equal(res.headers.get('x-pyplayground-offline-copy'), '1');
    assert.equal(res.headers.get('cache-control'), 'no-store', "browsers don't keep the stand-in");
    assert.equal(res.headers.get('content-security-policy'), "default-src 'none'", 'security headers kept');
});

test('a 5xx from the app also falls back to the copy', async () => {
    const cache = fakeCache();
    await run(SHARE, up('saved'), cache);
    const res = await run(SHARE, up('bad gateway', 502), cache);
    assert.equal(await res.text(), 'saved');
});

test('unreachable and no copy: the usual offline answer', async () => {
    const res = await run(SHARE, down, fakeCache());
    assert.equal(res.status, 503);
    assert.equal(res.headers.get('retry-after'), '120');
});

test("a 5xx with no copy is passed through", async () => {
    const res = await run(SHARE, up('bad gateway', 502), fakeCache());
    assert.equal(res.status, 502);
});

test('a 404 from the app removes the copy, so revoked links stay dead', async () => {
    const cache = fakeCache();
    await run(SHARE, up('shared'), cache);
    const res = await run(SHARE, up('gone', 404), cache);
    assert.equal(res.status, 404);
    assert.equal(cache.store.size, 0);
    assert.equal((await run(SHARE, down, cache)).status, 503, 'nothing left to serve');
});

test('other answers (e.g. 429) are passed through and leave the copy alone', async () => {
    const cache = fakeCache();
    await run(SHARE, up('shared'), cache);
    const res = await run(SHARE, up('slow down', 429), cache);
    assert.equal(res.status, 429);
    assert.equal(await (await run(SHARE, down, cache)).text(), 'shared');
});

test('each embed theme has its own copy', async () => {
    const cache = fakeCache();
    await run('/embed/Xb2kQ9fLr0aZ?theme=light', up('light'), cache);
    await run('/embed/Xb2kQ9fLr0aZ', up('dark'), cache);
    assert.equal(await (await run('/embed/Xb2kQ9fLr0aZ?theme=light', down, cache)).text(), 'light');
    assert.equal(await (await run('/embed/Xb2kQ9fLr0aZ', down, cache)).text(), 'dark');
});

test('pages without offline copies never touch the cache', async () => {
    const cache = fakeCache();
    await run('/', up('playground'), cache);
    assert.equal(cache.store.size, 0);
    assert.equal((await run('/', down, cache)).status, 503);
});
