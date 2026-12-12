import assert from 'node:assert/strict';
import {afterEach, beforeEach, test} from 'node:test';

class FakeEventTarget {
    constructor() {
        this.listeners = {};
    }

    addEventListener(type, handler, options = {}) {
        if (!this.listeners[type]) this.listeners[type] = [];
        this.listeners[type].push({handler, once: options.once});
    }

    dispatch(type, value = {}) {
        for (const listener of [...(this.listeners[type] || [])]) {
            listener.handler(Object.assign({type}, value));
            if (listener.once) {
                this.listeners[type] = this.listeners[type].filter(item => item !== listener);
            }
        }
    }
}

class FakeHTMLElement extends FakeEventTarget {
    constructor() {
        super();
        this.isConnected = false;
        this.children = [];
    }

    appendChild(child) {
        this.children.push(child);
    }
}

class FakeVideo extends FakeEventTarget {
    constructor() {
        super();
        this.style = {};
        this.controls = false;
        this.paused = false;
        this.seeking = false;
        this.currentTime = 0;
        this.srcObject = null;
        this.videoWidth = 640;
        this.videoHeight = 360;
        this.seekable = {length: 0};
        this.playCalls = 0;
        this.canPlayType = type => type.includes('mpegurl') ? 'maybe' : '';
    }

    play() {
        this.playCalls++;
        return Promise.resolve();
    }

    removeAttribute(name) {
        delete this[name];
    }
}

class FakeSourceBuffer extends FakeEventTarget {
    constructor() {
        super();
        this.updating = false;
        this.appended = [];
        this.removed = [];
        this.buffered = timeRanges([]);
    }

    appendBuffer(data) {
        this.appended.push(data);
        this.updating = true;
    }

    remove(start, end) {
        this.removed.push([start, end]);
        this.updating = true;
    }

    finish() {
        this.updating = false;
        this.dispatch('updateend');
    }
}

function timeRanges(ranges) {
    return {
        length: ranges.length,
        start: index => ranges[index][0],
        end: index => ranges[index][1],
    };
}

class FakeMediaSource extends FakeEventTarget {
    static isTypeSupported(type) {
        return type.includes('avc1') || type.includes('mp4a');
    }

    constructor() {
        super();
        this.readyState = 'closed';
        this.sourceBuffers = [];
        FakeMediaSource.latest = this;
    }

    addSourceBuffer(type) {
        this.lastType = type;
        const sourceBuffer = new FakeSourceBuffer();
        this.sourceBuffers.push(sourceBuffer);
        return sourceBuffer;
    }

    open() {
        this.readyState = 'open';
        this.dispatch('sourceopen');
    }

    setLiveSeekableRange(start, end) {
        this.liveSeekableRange = [start, end];
    }
}

class FakeManagedMediaSource extends FakeMediaSource {}

class FakeWebSocket extends FakeEventTarget {
    constructor(url) {
        super();
        this.url = url;
        this.readyState = FakeWebSocket.CONNECTING;
        this.sent = [];
        FakeWebSocket.latest = this;
    }

    send(value) {
        this.sent.push(value);
    }

    close() {
        this.readyState = FakeWebSocket.CLOSED;
        this.dispatch('close');
    }

    open() {
        this.readyState = FakeWebSocket.OPEN;
        this.dispatch('open');
    }

    message(data) {
        this.dispatch('message', {data});
    }
}
FakeWebSocket.CONNECTING = 0;
FakeWebSocket.OPEN = 1;
FakeWebSocket.CLOSING = 2;
FakeWebSocket.CLOSED = 3;

class FakePeerConnection extends FakeEventTarget {
    constructor(config) {
        super();
        this.config = config;
        this.connectionState = 'new';
        this.transceivers = [];
        this.senders = [];
        this.candidates = [];
        FakePeerConnection.latest = this;
    }

    addTransceiver(trackOrKind, options) {
        const transceiver = {trackOrKind, options, receiver: {track: {kind: trackOrKind}}};
        this.transceivers.push(transceiver);
        return transceiver;
    }

    getTransceivers() { return this.transceivers; }
    getSenders() { return this.senders; }
    createOffer() { return Promise.resolve({type: 'offer', sdp: 'offer-sdp'}); }
    setLocalDescription(value) { this.localDescription = value; return Promise.resolve(); }
    setRemoteDescription(value) { this.remoteDescription = value; return Promise.resolve(); }
    addIceCandidate(value) { this.candidates.push(value); return Promise.resolve(); }
    close() { this.closed = true; }
}

globalThis.HTMLElement = FakeHTMLElement;
globalThis.WebSocket = FakeWebSocket;
globalThis.RTCPeerConnection = FakePeerConnection;
globalThis.MediaStream = class {
    constructor(tracks) { this.tracks = tracks; }
    getVideoTracks() { return this.tracks.filter(track => track.kind === 'video'); }
    getAudioTracks() { return this.tracks.filter(track => track.kind === 'audio'); }
};
globalThis.location = {origin: 'http://localhost:1984'};
globalThis.URL = {
    createObjectURL: () => 'blob:fake-mse',
    revokeObjectURL: () => {},
};
globalThis.btoa = value => Buffer.from(value, 'binary').toString('base64');
globalThis.window = {
    navigator: {userAgent: 'Chrome/120'},
    MediaSource: FakeMediaSource,
    RTCPeerConnection: FakePeerConnection,
    btoa: globalThis.btoa,
};
Object.defineProperty(globalThis, 'navigator', {configurable: true, value: {
    mediaDevices: {getUserMedia: async () => ({getTracks: () => [{kind: 'audio'}]})},
}});
globalThis.document = {
    hidden: false,
    elements: [],
    createElement(tag) {
        if (tag === 'canvas') {
            const canvas = {
                getContext: () => ({drawImage: (...args) => { this.lastDraw = args; }}),
                toDataURL: () => 'data:image/jpeg;base64,poster',
            };
            this.elements.push(canvas);
            return canvas;
        }
        const element = new FakeVideo();
        this.elements.push(element);
        return element;
    },
    addEventListener() {},
};

const {VideoRTC} = await import('../www/video-rtc.js');

function makePlayer() {
    const player = new VideoRTC();
    player.video = new FakeVideo();
    player.ws = new FakeWebSocket('ws://localhost/ws');
    player.ws.readyState = FakeWebSocket.OPEN;
    player.onmessage = {};
    player.ondata = null;
    return player;
}

beforeEach(() => {
    window.navigator.userAgent = 'Chrome/120';
    window.MediaSource = FakeMediaSource;
    delete window.ManagedMediaSource;
    FakeMediaSource.latest = null;
});

afterEach(() => {
    for (const key of ['IntersectionObserver']) delete window[key];
    delete globalThis.IntersectionObserver;
});

test('initializes defaults, filters codecs, and encodes binary data', () => {
    const player = new VideoRTC();
    assert.equal(player.mode, 'webrtc,mse,hls,mjpeg');
    assert.equal(player.media, 'video,audio');
    assert.equal(player.codecs(() => true), player.CODECS.join());

    player.media = 'video';
    assert.ok(player.codecs(() => true).includes('avc1.640029'));
    assert.ok(!player.codecs(() => true).includes('mp4a.40.2'));
    assert.equal(VideoRTC.btoa(new Uint8Array([0, 1, 255]).buffer), 'AAH/');
});

test('normalizes source URLs and serializes websocket messages', () => {
    const player = makePlayer();
    player.onconnect = () => true;

    player.src = 'http://camera.local/ws';
    assert.equal(player.wsURL, 'ws://camera.local/ws');
    player.src = '/api/ws?src=camera';
    assert.equal(player.wsURL, 'ws://localhost:1984/api/ws?src=camera');
    player.src = 'ws://camera.local/ws';
    player.send({type: 'ping'});
    assert.deepEqual(player.ws.sent, ['{"type":"ping"}']);
});

test('connects once and dispatches websocket messages by mode', () => {
    const player = new VideoRTC();
    player.wsURL = 'ws://camera/ws';
    player.mode = 'mse,webrtc,mjpeg';
    player.onmse = () => {};
    player.onwebrtc = () => {};
    let received;
    player.onmjpeg = () => { received = 'mjpeg'; };
    assert.equal(player.onconnect(), false);
    player.isConnected = true;
    assert.equal(player.onconnect(), true);
    const ws = FakeWebSocket.latest;
    assert.equal(ws.binaryType, 'arraybuffer');
    assert.equal(player.onconnect(), false);

    ws.open();
    ws.message(JSON.stringify({type: 'error', value: 'mse unavailable'}));
    assert.equal(received, 'mjpeg');
    assert.equal(player.wsState, FakeWebSocket.OPEN);
});

test('creates the video element, applies styles, and installs visibility observer', () => {
    const player = new VideoRTC();
    player.background = false;
    player.visibilityCheck = false;
    player.visibilityThreshold = 0.5;
    player.isConnected = true;
    let observed;
    window.IntersectionObserver = class {
        constructor(callback, options) { this.callback = callback; this.options = options; }
        observe(target) { observed = [target, this.options.threshold]; }
    };
    globalThis.IntersectionObserver = window.IntersectionObserver;
    player.onconnect = () => {};
    player.oninit();
    assert.equal(player.video.controls, true);
    assert.equal(player.video.style.width, '100%');
    assert.deepEqual(observed, [player, 0.5]);
});

test('autoplay recovery mutes after a NotAllowedError', async () => {
    const player = makePlayer();
    let calls = 0;
    player.video.play = () => {
        calls++;
        return calls === 1 ? Promise.reject(Object.assign(new Error(), {name: 'NotAllowedError'})) : Promise.resolve();
    };
    player.video.muted = false;
    player.play();
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(player.video.muted, true);
    assert.equal(calls, 2);
});

test('disconnect cleans websocket, peer connection, and video sources', () => {
    const player = makePlayer();
    const track = {stopped: false, stop() { this.stopped = true; }};
    player.pc = new FakePeerConnection({});
    player.pc.senders = [{track}];
    player.ondisconnect();
    assert.equal(player.ws, null);
    assert.equal(player.pc, null);
    assert.equal(track.stopped, true);
    assert.equal(player.video.srcObject, null);
});

test('selects MSE, HLS, MP4, WebRTC, and MJPEG modes from capabilities', () => {
    const player = makePlayer();
    player.mode = 'mse,webrtc,mjpeg';
    player.onmse = () => {};
    player.onwebrtc = () => {};
    player.onmjpeg = () => {};
    assert.deepEqual(player.onopen(), ['mse', 'webrtc']);

    delete window.MediaSource;
    player.mode = 'hls';
    player.onhls = () => {};
    assert.deepEqual(player.onopen(), ['hls']);

    player.mode = 'mp4';
    player.onmp4 = () => {};
    assert.deepEqual(player.onopen(), ['mp4']);

    player.mode = 'mjpeg';
    player.onmjpeg = () => {};
    assert.deepEqual(player.onopen(), ['mjpeg']);
});

test('closes a connecting peer on websocket close and schedules reconnect', () => {
    const player = makePlayer();
    player.wsState = FakeWebSocket.OPEN;
    player.connectTS = Date.now() - player.RECONNECT_TIMEOUT;
    player.pc = new FakePeerConnection({});
    player.pcState = FakeWebSocket.CONNECTING;
    player.onclose();
    assert.equal(player.wsState, FakeWebSocket.CONNECTING);
    assert.equal(player.pc, null);
    assert.ok(player.reconnectTID);
    clearTimeout(player.reconnectTID);
});

test('negotiates MSE MIME type and appends websocket fragments', () => {
    const player = makePlayer();
    player.mode = 'mse';
    player.onmse();
    const mediaSource = FakeMediaSource.latest;
    mediaSource.open();
    assert.ok(player.ws.sent.some(value => JSON.parse(value).type === 'mse'));

    player.onmessage.mse({type: 'mse', value: 'video/mp4; codecs="avc1.640029"'});
    assert.equal(mediaSource.lastType, 'video/mp4; codecs="avc1.640029"');
    const fragment = new Uint8Array([1, 2, 3]).buffer;
    player.ondata(fragment);
    assert.equal(mediaSource.sourceBuffers[0].appended[0], fragment);
    assert.equal(player.mseCodecs, 'video/mp4; codecs="avc1.640029"');
});

test('queues MSE fragments in arrival order and batches them after updateend', () => {
    const player = makePlayer();
    player.mode = 'mse';
    player.onmse();
    FakeMediaSource.latest.open();
    player.onmessage.mse({type: 'mse', value: 'video/mp4; codecs="avc1.640029"'});
    const sb = FakeMediaSource.latest.sourceBuffers[0];

    player.ondata(new Uint8Array([1]).buffer);
    player.ondata(new Uint8Array([2, 3]).buffer);
    player.ondata(new Uint8Array([4]).buffer);
    assert.equal(sb.appended.length, 1);
    sb.buffered = timeRanges([[0, 1]]);
    sb.finish();
    assert.deepEqual(Array.from(new Uint8Array(sb.appended[1])), [2, 3, 4]);
});

test('reports an MSE pending-byte limit overflow', () => {
    const player = makePlayer();
    const warn = console.warn;
    console.warn = () => {};
    player.onmse();
    FakeMediaSource.latest.open();
    player.onmessage.mse({type: 'mse', value: 'video/mp4; codecs="avc1.640029"'});
    const sb = FakeMediaSource.latest.sourceBuffers[0];
    sb.updating = true;
    // The constructed MSE instance uses the 8 MiB default limit.
    player.ondata(new ArrayBuffer(8 * 1024 * 1024));
    player.ondata(new ArrayBuffer(1));
    assert.equal(player.ws.readyState, FakeWebSocket.CLOSED);
    console.warn = warn;
});

test('reconnects without MSE when the browser refuses its codecs', async () => {
    const player = new VideoRTC();
    player.video = new FakeVideo();
    player.isConnected = true;
    player.wsURL = 'ws://camera/ws';
    player.RECONNECT_TIMEOUT = 0;

    const refusing = Base => class extends Base {
        addSourceBuffer(type) {
            throw Object.assign(new Error(`The type provided ('${type}') is unsupported.`), {name: 'NotSupportedError'});
        }
    };
    const refuse = async mode => {
        player.mode = mode;
        player.onconnect();
        const ws1 = FakeWebSocket.latest;
        ws1.open();
        FakeMediaSource.latest.open();
        const warn = console.warn;
        console.warn = () => {};
        ws1.message(JSON.stringify({type: 'mse', value: 'video/mp4; codecs="hvc1.1.6.L153.B0"'}));
        console.warn = warn;
        assert.equal(ws1.readyState, FakeWebSocket.CLOSED);
        assert.equal(player.mseCodecs, '');

        await new Promise(resolve => setTimeout(resolve, 5));
        const ws2 = FakeWebSocket.latest;
        assert.notEqual(ws2, ws1);
        ws2.open();
        return ws2;
    };

    window.MediaSource = refusing(FakeMediaSource);
    const ws = await refuse('mse,mjpeg');
    assert.deepEqual(ws.sent.map(value => JSON.parse(value).type), ['mjpeg']);

    player.ondisconnect();
    assert.equal(player.mseRefused, false);

    // Safari 17+ attaches ManagedMediaSource with srcObject, which outranks the HLS src.
    window.ManagedMediaSource = refusing(FakeManagedMediaSource);
    const hls = await refuse('mse,hls');
    assert.deepEqual(hls.sent.map(value => JSON.parse(value).type), ['hls']);
    hls.message(JSON.stringify({type: 'hls', value: '#EXTM3U\nhls/playlist.m3u8?id=1'}));
    assert.equal(player.video.srcObject, null);
    assert.match(player.video.src, /^data:application\/vnd\.apple\.mpegurl;base64,/);
});

test('evicts old MSE data and retries a quota-exceeded fragment', () => {
    const player = makePlayer();
    player.onmse();
    FakeMediaSource.latest.open();
    player.onmessage.mse({type: 'mse', value: 'video/mp4; codecs="avc1.640029"'});
    const sb = FakeMediaSource.latest.sourceBuffers[0];
    sb.buffered = timeRanges([[0, 40]]);
    player.video.currentTime = 35;
    const append = sb.appendBuffer;
    sb.appendBuffer = data => {
        if (!sb.failedOnce) {
            sb.failedOnce = true;
            throw Object.assign(new Error(), {name: 'QuotaExceededError'});
        }
        append.call(sb, data);
    };
    const fragment = new Uint8Array([5]).buffer;
    player.ondata(fragment);
    assert.deepEqual(sb.removed, [[0, 20]]);
    sb.finish();
    assert.equal(sb.appended[0], fragment);
});

test('trims MSE history and adjusts playback toward the live edge', () => {
    const player = makePlayer();
    player.onmse();
    FakeMediaSource.latest.open();
    player.onmessage.mse({type: 'mse', value: 'video/mp4; codecs="avc1.640029"'});
    const sb = FakeMediaSource.latest.sourceBuffers[0];
    sb.buffered = timeRanges([[0, 60]]);
    player.video.currentTime = 20;
    player.ondata(new Uint8Array([1]).buffer);
    sb.finish();
    assert.deepEqual(sb.removed, [[0, 30]]);

    // Model the end of the removal operation and the trimmed range.
    sb.updating = false;
    sb.buffered = timeRanges([[40, 60]]);
    player.video.currentTime = 56;
    player.ondata(new Uint8Array([2]).buffer);
    sb.finish();
    assert.deepEqual(FakeMediaSource.latest.liveSeekableRange, [40, 60]);
    assert.equal(player.video.playbackRate, 1.1);
});

test('sets Safari managed MSE options and seeks to the live edge when far behind', () => {
    window.navigator.userAgent = 'Mozilla/5.0 AppleWebKit/605.1 Version/17.0 Safari/605.1';
    window.ManagedMediaSource = FakeManagedMediaSource;
    const player = makePlayer();
    player.onmse();
    const mediaSource = FakeManagedMediaSource.latest;
    mediaSource.open();
    assert.equal(player.video.disableRemotePlayback, true);
    player.onmessage.mse({type: 'mse', value: 'video/mp4; codecs="avc1.640029"'});
    assert.equal(mediaSource.duration, Infinity);
    const sb = mediaSource.sourceBuffers[0];
    sb.buffered = timeRanges([[0, 20]]);
    player.video.currentTime = 5;
    player.ondata(new Uint8Array([1]).buffer);
    sb.finish();
    assert.equal(player.video.currentTime, 19);
});

test('handles HLS, MP4 canvas snapshots, and MJPEG posters', () => {
    const player = makePlayer();
    player.wsURL = 'ws://camera.local/ws?src=front';
    player.onmessage = {};
    player.onhls();
    const playlist = '#EXTM3U\nhls/stream.m3u8';
    player.onmessage.hls({type: 'hls', value: playlist});
    assert.ok(player.video.src.startsWith('data:application/vnd.apple.mpegurl;base64,'));

    player.onmp4();
    const hiddenVideo = document.elements[document.elements.length - 1];
    player.ondata(new Uint8Array([1, 2]).buffer);
    assert.ok(hiddenVideo.src.startsWith('data:video/mp4;base64,'));
    hiddenVideo.dispatch('loadeddata');
    assert.equal(player.video.poster, 'data:image/jpeg;base64,poster');

    player.onmjpeg();
    player.ondata(new Uint8Array([255, 216]).buffer);
    assert.equal(player.video.controls, false);
    assert.equal(player.video.poster, 'data:image/jpeg;base64,/9g=');
});

test('creates offers with requested media and optional microphone', async () => {
    const player = makePlayer();
    player.media = 'video,audio,microphone';
    const pc = new FakePeerConnection({});
    const offer = await player.createOffer(pc);
    assert.equal(offer.sdp, 'offer-sdp');
    assert.deepEqual(pc.transceivers.map(item => item.options.direction), ['sendonly', 'recvonly', 'recvonly']);
    assert.equal(pc.localDescription.sdp, 'offer-sdp');
});

test('handles WebRTC signaling, candidates, errors, and peer video selection', async () => {
    const player = makePlayer();
    player.mode = 'webrtc';
    player.onmessage = {};
    player.onwebrtc();
    const pc = player.pc;
    await new Promise(resolve => setImmediate(resolve));
    assert.ok(player.ws.sent.some(value => JSON.parse(value).type === 'webrtc/offer'));
    player.onmessage.webrtc({type: 'webrtc/candidate', value: 'candidate:1'});
    player.onmessage.webrtc({type: 'webrtc/answer', value: 'answer-sdp'});
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(pc.candidates[0].candidate, 'candidate:1');
    assert.equal(pc.remoteDescription.sdp, 'answer-sdp');

    const video2 = new FakeVideo();
    video2.srcObject = new MediaStream([{kind: 'video'}, {kind: 'audio'}]);
    const stream = video2.srcObject;
    pc.remoteDescription = {sdp: 'H265/90000'};
    player.mseCodecs = 'avc1.640029';
    player.onpcvideo(video2);
    assert.equal(player.video.srcObject, stream);
    assert.equal(player.pcState, FakeWebSocket.OPEN);
    assert.equal(player.ws, null);
});

test('keeps the MSE stream when it has higher codec priority', () => {
    const player = makePlayer();
    const track = {stopped: false, stop() { this.stopped = true; }};
    player.pc = new FakePeerConnection({});
    player.pc.remoteDescription = {sdp: ''};
    player.pc.senders = [{track}];
    const video2 = new FakeVideo();
    video2.srcObject = new MediaStream([{kind: 'video'}]);
    player.mseCodecs = 'hvc1.1.6.L153.B0';

    player.onpcvideo(video2);

    assert.equal(player.pc, null);
    assert.equal(track.stopped, true);
    assert.equal(player.video.srcObject, null);
    assert.equal(video2.srcObject, null);
});

test('filters UDP candidates in WebRTC TCP mode and handles connection failure', () => {
    const player = makePlayer();
    player.mode = 'webrtc/tcp';
    player.onmessage = {};
    player.onconnect = () => { player.reconnectRequested = true; };
    player.onwebrtc();
    const pc = player.pc;

    pc.dispatch('icecandidate', {candidate: {protocol: 'udp', toJSON: () => ({candidate: 'candidate udp'})}});
    assert.equal(player.ws.sent.length, 0);
    player.onmessage.webrtc({type: 'webrtc/candidate', value: 'candidate:1 udp 123'});
    assert.equal(pc.candidates.length, 0);

    pc.connectionState = 'failed';
    pc.dispatch('connectionstatechange');
    assert.equal(pc.closed, true);
    assert.equal(player.pc, null);
    assert.equal(player.reconnectRequested, true);
});

test('runs visibility lifecycle hooks and seeks to the latest range on reconnect', () => {
    const player = new VideoRTC();
    player.video = new FakeVideo();
    player.video.seekable = {length: 2, end: index => [10, 30][index]};
    let connects = 0;
    player.onconnect = () => { connects++; };
    player.connectedCallback();
    assert.equal(player.video.currentTime, 30);
    assert.equal(player.video.playCalls, 1);
    assert.equal(connects, 1);

    player.background = false;
    player.wsState = FakeWebSocket.OPEN;
    player.DISCONNECT_TIMEOUT = 0;
    let disconnected = false;
    player.ondisconnect = () => { disconnected = true; };
    player.disconnectedCallback();
    return new Promise(resolve => setTimeout(() => {
        assert.equal(disconnected, true);
        resolve();
    }, 5));
});
