import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import test from 'node:test';
import {fileURLToPath} from 'node:url';
import {runInNewContext} from 'node:vm';

const filename = fileURLToPath(new URL('./ufanet.js', import.meta.url));
const script = readFileSync(filename, 'utf8');

function panel(fetch) {
    function element() {
        return {
            children: [],
            handlers: {},
            nextElementSibling: {style: {}},
            addEventListener(name, fn) { this.handlers[name] = fn; },
            replaceChildren() { this.children = []; },
            append(child) { this.children.push(child); },
        };
    }

    const browse = element();
    const add = element();
    const status = element();
    const list = element();
    const ids = {'ufanet': browse, 'ufanet-import': add, 'ufanet-status': status, 'ufanet-cameras': list};
    runInNewContext(script, {
        document: {getElementById: (id) => ids[id], createElement: element},
        fetch, URL, URLSearchParams, location: {href: 'http://example.test/go2rtc/add.html'},
    }, {filename});
    return {browse, add, status, list};
}

function response(status, data) {
    return {status, ok: status < 400, json: async () => data, text: async () => data};
}

test('Ufanet imports through a base path, preserves existing sources and retries failures', async () => {
    const items = [
        {id: 'door', name: '<img src=x>', location: 'Entrance', info: 'home / intercom / RTSP v1', url: 'ufanet://home/door/rtsp'},
        {id: 'yard', name: 'Yard', location: 'Yard', info: 'home / camera / HLS v1', url: 'ufanet://home/yard'},
    ];
    let yardAttempts = 0;
    const {browse, add, status, list} = panel(async (url, init) => {
        assert.equal(url.origin, 'http://example.test');
        if (url.pathname === '/go2rtc/api/ufanet') {
            assert.equal(init.cache, 'no-store');
            return response(200, {sources: items});
        }
        assert.equal(url.pathname, '/go2rtc/api/streams');
        assert.equal(init.method, 'PUT');
        assert.equal(init.headers['If-None-Match'], '*');
        const id = url.searchParams.get('name');
        const camera = items.find((item) => item.id === id);
        assert.equal(url.searchParams.get('src'), camera.url);
        assert.equal(url.searchParams.has('comment'), false);
        assert.equal(init.body.get('comment'), id === 'door' ?
            '<img src=x> · Entrance · home / intercom / RTSP v1' : 'Yard · home / camera / HLS v1');
        if (id === 'door') return response(412, 'stream already exists');
        return ++yardAttempts === 1 ? response(400, 'config not writable\n') : response(200, '');
    });

    await browse.handlers.click();
    assert.equal(list.children[0].textContent, '<img src=x> · Entrance · home / intercom / RTSP v1');
    assert.equal(add.disabled, false);
    await add.handlers.click();
    assert.equal(status.textContent, 'Added 0, already present 1. Failed to add Yard (config not writable)');
    assert.equal(add.disabled, false);
    await add.handlers.click();
    assert.equal(status.textContent, 'Added 1, already present 1');
});

test('Ufanet leaves the import disabled when discovery fails', async () => {
    const {browse, add, status, list} = panel(async () => response(502, 'camera service unavailable'));
    await browse.handlers.click();
    assert.equal(status.textContent, 'camera service unavailable');
    assert.equal(list.children.length, 0);
    assert.equal(add.disabled, true);
    assert.equal(browse.disabled, false);
});

test('Ufanet accepts an empty catalog and rejects a malformed response', async () => {
    let reply = response(200, {sources: []});
    const {browse, add, status, list} = panel(async () => reply);
    await browse.handlers.click();
    assert.equal(status.textContent, '0 streams available');
    assert.equal(add.disabled, true);

    reply = response(200, {});
    await browse.handlers.click();
    assert.equal(status.textContent, 'Invalid camera catalog');
    assert.equal(list.children.length, 0);
    assert.equal(add.disabled, true);
});
