import {WebCodecsPlayer} from './video-webcodecs.js';

/**
 * VideoRTC v1.6.0 - Video player for go2rtc streaming application.
 *
 * All modern web technologies are supported in almost any browser except Apple Safari.
 *
 * Support:
 * - ECMAScript 2017 (ES8) = ES6 + async
 * - RTCPeerConnection for Safari iOS 11.0+
 * - IntersectionObserver for Safari iOS 12.2+
 * - ManagedMediaSource for Safari 17+
 *
 * Doesn't support:
 * - MediaSource for Safari iOS
 * - Customized built-in elements (extends HTMLVideoElement) because Safari
 * - Autoplay for WebRTC in Safari
 */
export class VideoRTC extends HTMLElement {
    constructor() {
        super();

        this.DISCONNECT_TIMEOUT = 5000;
        this.RECONNECT_TIMEOUT = 15000;

        this.CODECS = [
            'avc1.640029',      // H.264 high 4.1 (Chromecast 1st and 2nd Gen)
            'avc1.64002A',      // H.264 high 4.2 (Chromecast 3rd Gen)
            'avc1.640033',      // H.264 high 5.1 (Chromecast with Google TV)
            'hvc1.1.6.L153.B0', // H.265 main 5.1 (Chromecast Ultra)
            'mp4a.40.2',        // AAC LC
            'mp4a.40.5',        // AAC HE
            'flac',             // FLAC (PCM compatible)
            'opus',             // OPUS Chrome, Firefox
        ];

        /**
         * [config] Supported modes (webrtc, webrtc/tcp, mse, hls, mp4, mjpeg, webcodecs).
         * @type {string}
         */
        this.mode = 'webrtc,mse,hls,mjpeg';

        /**
         * [config] Renderer cascade for WebCodecs (webgpu, webgl, 2d).
         * Order defines priority. Default: try all in order.
         * @type {string}
         */
        this.renderer = 'webgpu,webgl,2d';

        /**
         * [Config] Requested medias (video, audio, microphone).
         * @type {string}
         */
        this.media = 'video,audio';

        /**
         * [config] Run stream when not displayed on the screen. Default `false`.
         * @type {boolean}
         */
        this.background = false;

        /**
         * [config] Run stream only when player in the viewport. Stop when user scroll out player.
         * Value is percentage of visibility from `0` (not visible) to `1` (full visible).
         * Default `0` - disable;
         * @type {number}
         */
        this.visibilityThreshold = 0;

        /**
         * [config] Run stream only when browser page on the screen. Stop when user change browser
         * tab or minimize browser windows.
         * @type {boolean}
         */
        this.visibilityCheck = true;

        /**
         * [config] WebRTC configuration
         * @type {RTCConfiguration}
         */
        this.pcConfig = {
            bundlePolicy: 'max-bundle',
            iceServers: [{urls: ['stun:stun.cloudflare.com:3478', 'stun:stun.l.google.com:19302']}],
            sdpSemantics: 'unified-plan',  // important for Chromecast 1
        };

        /**
         * [info] WebSocket connection state. Values: CONNECTING, OPEN, CLOSED
         * @type {number}
         */
        this.wsState = WebSocket.CLOSED;

        /**
         * [info] WebRTC connection state.
         * @type {number}
         */
        this.pcState = WebSocket.CLOSED;

        /**
         * @type {HTMLVideoElement}
         */
        this.video = null;

        /**
         * @type {WebSocket}
         */
        this.ws = null;

        /**
         * @type {string|URL}
         */
        this.wsURL = '';

        /**
         * @type {RTCPeerConnection}
         */
        this.pc = null;

        /**
         * @type {number}
         */
        this.connectTS = 0;

        /**
         * @type {string}
         */
        this.mseCodecs = '';

        /**
         * [internal] Disconnect TimeoutID.
         * @type {number}
         */
        this.disconnectTID = 0;

        /**
         * [internal] Reconnect TimeoutID.
         * @type {number}
         */
        this.reconnectTID = 0;

        /**
         * [internal] Handler for receiving Binary from WebSocket.
         * @type {Function}
         */
        this.ondata = null;

        /**
         * [internal] Handlers list for receiving JSON from WebSocket.
         * @type {Object.<string,Function>}
         */
        this.onmessage = null;
    }

    /**
     * Set video source (WebSocket URL). Support relative path.
     * @param {string|URL} value
     */
    set src(value) {
        if (typeof value !== 'string') value = value.toString();
        if (value.startsWith('http')) {
            value = 'ws' + value.substring(4);
        } else if (value.startsWith('/')) {
            value = 'ws' + location.origin.substring(4) + value;
        }

        this.wsURL = value;

        this.onconnect();
    }

    /**
     * Play video. Support automute when autoplay blocked.
     * https://developer.chrome.com/blog/autoplay/
     */
    play() {
        this.video.play().catch(er => {
            // The HTML spec requires NotAllowedError when autoplay is blocked.
            // Some browsers (e.g. older Safari versions) may return AbortError,
            // which can also indicate interrupted playback or a source change.
            if (!this.video.muted && er.name === 'NotAllowedError') {
                this.video.muted = true;
                this.video.play().catch(er => {
                    console.warn(er);
                });
            } else {
                console.warn(er);
            }
        });
    }

    /**
     * Send message to server via WebSocket
     * @param {Object} value
     */
    send(value) {
        if (this.ws) this.ws.send(JSON.stringify(value));
    }

    /** @param {Function} isSupported */
    codecs(isSupported) {
        return this.CODECS
            .filter(codec => this.media.includes(codec.includes('vc1') ? 'video' : 'audio'))
            .filter(codec => isSupported(`video/mp4; codecs="${codec}"`)).join();
    }

    /**
     * `CustomElement`. Invoked each time the custom element is appended into a
     * document-connected element.
     */
    connectedCallback() {
        if (this.disconnectTID) {
            clearTimeout(this.disconnectTID);
            this.disconnectTID = 0;
        }

        // because video autopause on disconnected from DOM
        if (this.video) {
            const seek = this.video.seekable;
            if (seek.length > 0) {
                this.video.currentTime = seek.end(seek.length - 1);
            }
            this.play();
        } else {
            this.oninit();
        }

        this.onconnect();
    }

    /**
     * `CustomElement`. Invoked each time the custom element is disconnected from the
     * document's DOM.
     */
    disconnectedCallback() {
        if (this.background || this.disconnectTID) return;
        if (this.wsState === WebSocket.CLOSED && this.pcState === WebSocket.CLOSED) return;

        this.disconnectTID = setTimeout(() => {
            if (this.reconnectTID) {
                clearTimeout(this.reconnectTID);
                this.reconnectTID = 0;
            }

            this.disconnectTID = 0;

            this.ondisconnect();
        }, this.DISCONNECT_TIMEOUT);
    }

    /**
     * Creates child DOM elements. Called automatically once on `connectedCallback`.
     */
    oninit() {
        this.video = document.createElement('video');
        this.video.controls = true;
        this.video.playsInline = true;
        this.video.preload = 'auto';

        this.video.style.display = 'block'; // fix bottom margin 4px
        this.video.style.width = '100%';
        this.video.style.height = '100%';

        this.appendChild(this.video);

        this.video.addEventListener('error', () => {
            const err = this.video.error;
            // https://developer.mozilla.org/en-US/docs/Web/API/MediaError/code
            const MEDIA_ERRORS = {
                1: 'MEDIA_ERR_ABORTED',
                2: 'MEDIA_ERR_NETWORK',
                3: 'MEDIA_ERR_DECODE',
                4: 'MEDIA_ERR_SRC_NOT_SUPPORTED'
            };
            console.error('[VideoRTC] Video error:', {
                error: err ? MEDIA_ERRORS[err.code] : 'unknown',
                message: err ? err.message : 'unknown',
                codecs: this.mseCodecs || 'not set',
                readyState: this.video.readyState,
                networkState: this.video.networkState,
                currentTime: this.video.currentTime
            });
            if (this.ws) this.ws.close(); // run reconnect for broken MSE stream
        });

        // all Safari lies about supported audio codecs
        const m = window.navigator.userAgent.match(/Version\/(\d+).+Safari/);
        if (m) {
            // AAC from v13, FLAC from v14, OPUS - unsupported
            const skip = m[1] < '13' ? 'mp4a.40.2' : m[1] < '14' ? 'flac' : 'opus';
            this.CODECS.splice(this.CODECS.indexOf(skip));
        }

        if (this.background) return;

        if ('hidden' in document && this.visibilityCheck) {
            document.addEventListener('visibilitychange', () => {
                if (document.hidden) {
                    this.disconnectedCallback();
                } else if (this.isConnected) {
                    this.connectedCallback();
                }
            });
        }

        if ('IntersectionObserver' in window && this.visibilityThreshold) {
            const observer = new IntersectionObserver(entries => {
                entries.forEach(entry => {
                    if (!entry.isIntersecting) {
                        this.disconnectedCallback();
                    } else if (this.isConnected) {
                        this.connectedCallback();
                    }
                });
            }, {threshold: this.visibilityThreshold});
            observer.observe(this);
        }
    }

    /**
     * Connect to WebSocket. Called automatically on `connectedCallback`.
     * @return {boolean} true if the connection has started.
     */
    onconnect() {
        if (!this.isConnected || !this.wsURL || this.ws || this.pc) return false;

        // CLOSED or CONNECTING => CONNECTING
        this.wsState = WebSocket.CONNECTING;

        this.connectTS = Date.now();

        const ws = this.ws = new WebSocket(this.wsURL);
        ws.binaryType = 'arraybuffer';
        ws.addEventListener('open', () => {
            if (this.ws === ws) this.onopen();
        });
        ws.addEventListener('close', () => {
            if (this.ws === ws) this.onclose();
        });

        return true;
    }

    ondisconnect() {
        this.wsState = WebSocket.CLOSED;
        if (this.ws) {
            this.ws.close();
            this.ws = null;
        }

        this.pcState = WebSocket.CLOSED;
        if (this.pc) {
            this.pc.getSenders().forEach(sender => {
                if (sender.track) sender.track.stop();
            });
            this.pc.close();
            this.pc = null;
        }

        // cleanup WebCodecs resources
        if (this._wc) {
            this._wc.destroy();
            this._wc = null;
        }
        this.video.style.display = 'block';

        this.video.removeAttribute('src');
        this.video.srcObject = null;
    }

    /**
     * @returns {Array.<string>} of modes (mse, webrtc, etc.)
     */
    onopen() {
        // CONNECTING => OPEN
        this.wsState = WebSocket.OPEN;

        const ws = this.ws;
        ws.addEventListener('message', ev => {
            if (this.ws !== ws || ws.readyState !== WebSocket.OPEN) return;
            if (typeof ev.data === 'string') {
                const msg = JSON.parse(ev.data);
                for (const mode in this.onmessage) {
                    this.onmessage[mode](msg);
                }
            } else if (this.ondata) {
                this.ondata(ev.data);
            }
        });

        this.ondata = null;
        this.onmessage = {};

        const modes = [];

        if (this.mode.includes('webcodecs') && 'VideoDecoder' in window) {
            modes.push('webcodecs');
            this.onwebcodecs();
        } else if (this.mode.includes('mse') && ('MediaSource' in window || 'ManagedMediaSource' in window)) {
            modes.push('mse');
            this.onmse();
        } else if (this.mode.includes('hls') && this.video.canPlayType('application/vnd.apple.mpegurl')) {
            modes.push('hls');
            this.onhls();
        } else if (this.mode.includes('mp4')) {
            modes.push('mp4');
            this.onmp4();
        }

        if (this.mode.includes('webrtc') && 'RTCPeerConnection' in window) {
            modes.push('webrtc');
            this.onwebrtc();
        }

        if (this.mode.includes('mjpeg')) {
            if (modes.length) {
                this.onmessage['mjpeg'] = msg => {
                    if (msg.type !== 'error' || msg.value.indexOf(modes[0]) !== 0) return;
                    this.onmjpeg();
                };
            } else {
                modes.push('mjpeg');
                this.onmjpeg();
            }
        }

        return modes;
    }

    /**
     * @return {boolean} true if reconnection has started.
     */
    onclose() {
        if (this.wsState === WebSocket.CLOSED) return false;

        // A pending peer connection can no longer receive signaling.
        if (this.pc && this.pcState !== WebSocket.OPEN) {
            const pc = this.pc;
            this.pc = null;
            this.pcState = WebSocket.CLOSED;
            pc.getSenders().forEach(sender => {
                if (sender.track) sender.track.stop();
            });
            pc.close();
        }

        // CONNECTING, OPEN => CONNECTING
        this.wsState = WebSocket.CONNECTING;
        this.ws = null;

        // reconnect no more than once every X seconds
        const delay = Math.max(this.RECONNECT_TIMEOUT - (Date.now() - this.connectTS), 0);

        this.reconnectTID = setTimeout(() => {
            this.reconnectTID = 0;
            this.onconnect();
        }, delay);

        return true;
    }

    onmse() {
        const ws = this.ws;
        const active = () => this.ws === ws && ws.readyState === WebSocket.OPEN;
        const fail = e => {
            if (!active()) return;
            console.warn(e);
            ws.close();
        };
        const mse = new MSEPlayer(this.video, {
            isActive: active,
            isCurrent: handler => this.ondata === handler,
            onOpen: isTypeSupported => this.send({type: 'mse', value: this.codecs(isTypeSupported)}),
            onError: fail,
        });

        this.play();
        this.mseCodecs = '';

        this.onmessage['mse'] = msg => {
            // The server replies with the negotiated MP4 MIME type and codecs.
            if (msg.type !== 'mse' || !active() || !mse.isOpen) return;

            this.mseCodecs = msg.value;

            try {
                this.ondata = mse.createDataHandler(msg.value);
            } catch (e) {
                fail(e);
            }
        };
    }

    onwebcodecsready() {}

    onwebcodecserror(error) {}

    onwebcodecs() {
        this._wc = new WebCodecsPlayer(this, {
            cascade: this.renderer,
            media: this.media,
        });

        this.onmessage['webcodecs'] = msg => {
            if (msg.type !== 'webcodecs') return;
            this._wc.init(msg.value).then(result => {
                if (result.error) {
                    this.onwebcodecserror(result.error);
                } else {
                    this.video.style.display = 'none';
                    this.onwebcodecsready();
                }
            });
        };

        this.ondata = data => {
            if (this._wc) this._wc.feed(data);
        };

        this.send({type: 'webcodecs', value: ''});
    }

    onwebrtc() {
        const pc = new RTCPeerConnection(this.pcConfig);

        pc.addEventListener('icecandidate', ev => {
            if (this.pc !== pc) return;
            if (ev.candidate && this.mode.includes('webrtc/tcp') && ev.candidate.protocol === 'udp') return;

            const candidate = ev.candidate ? ev.candidate.toJSON().candidate : '';
            this.send({type: 'webrtc/candidate', value: candidate});
        });

        pc.addEventListener('connectionstatechange', () => {
            if (this.pc !== pc) return;
            if (pc.connectionState === 'connected') {
                const tracks = pc.getTransceivers()
                    .filter(tr => tr.currentDirection === 'recvonly') // skip inactive
                    .map(tr => tr.receiver.track);
                /** @type {HTMLVideoElement} */
                const video2 = document.createElement('video');
                video2.addEventListener('loadeddata', () => {
                    if (this.pc === pc) this.onpcvideo(video2);
                    else video2.srcObject = null;
                }, {once: true});
                video2.srcObject = new MediaStream(tracks);
            } else if (pc.connectionState === 'failed' || pc.connectionState === 'disconnected') {
                // release the microphone, a new one is requested on reconnect
                pc.getSenders().forEach(sender => {
                    if (sender.track) sender.track.stop();
                });
                pc.close(); // stop next events

                this.pcState = WebSocket.CLOSED;
                this.pc = null;

                this.onconnect();
            }
        });

        this.onmessage['webrtc'] = msg => {
            switch (msg.type) {
                case 'webrtc/candidate':
                    if (this.mode.includes('webrtc/tcp') && msg.value.includes(' udp ')) return;

                    pc.addIceCandidate({candidate: msg.value, sdpMid: '0'}).catch(er => {
                        console.warn(er);
                    });
                    break;
                case 'webrtc/answer':
                    pc.setRemoteDescription({type: 'answer', sdp: msg.value}).catch(er => {
                        console.warn(er);
                    });
                    break;
                case 'error':
                    if (!msg.value.includes('webrtc/offer')) return;
                    pc.close();
            }
        };

        this.createOffer(pc).then(offer => {
            if (this.pc === pc && this.ws && this.ws.readyState === WebSocket.OPEN) {
                this.send({type: 'webrtc/offer', value: offer.sdp});
            }
        });

        this.pcState = WebSocket.CONNECTING;
        this.pc = pc;
    }

    /**
     * @param pc {RTCPeerConnection}
     * @return {Promise<RTCSessionDescriptionInit>}
     */
    async createOffer(pc) {
        try {
            if (this.media.includes('microphone')) {
                const media = await navigator.mediaDevices.getUserMedia({audio: true});
                media.getTracks().forEach(track => {
                    pc.addTransceiver(track, {direction: 'sendonly'});
                });
            }
        } catch (e) {
            console.warn(e);
        }

        for (const kind of ['video', 'audio']) {
            if (this.media.includes(kind)) {
                pc.addTransceiver(kind, {direction: 'recvonly'});
            }
        }

        const offer = await pc.createOffer();
        await pc.setLocalDescription(offer);
        return offer;
    }

    /**
     * @param video2 {HTMLVideoElement}
     */
    onpcvideo(video2) {
        if (this.pc) {
            // Video+Audio > Video, H265 > H264, Video > Audio, WebRTC > MSE
            let rtcPriority = 0, msePriority = 0;

            /** @type {MediaStream} */
            const stream = video2.srcObject;
            if (stream.getVideoTracks().length > 0) {
                // not the best, but a pretty simple way to check a codec
                const isH265Supported = this.pc.remoteDescription.sdp.includes('H265/90000');
                rtcPriority += isH265Supported ? 0x240 : 0x220;
            }
            if (stream.getAudioTracks().length > 0) rtcPriority += 0x102;

            if (this.mseCodecs.includes('hvc1.')) msePriority += 0x230;
            if (this.mseCodecs.includes('avc1.')) msePriority += 0x210;
            if (this.mseCodecs.includes('mp4a.')) msePriority += 0x101;

            if (rtcPriority >= msePriority) {
                this.video.playbackRate = 1;
                this.video.srcObject = stream;
                this.play();

                this.pcState = WebSocket.OPEN;

                this.wsState = WebSocket.CLOSED;
                if (this.ws) {
                    this.ws.close();
                    this.ws = null;
                }
            } else {
                this.pcState = WebSocket.CLOSED;
                if (this.pc) {
                    this.pc.getSenders().forEach(sender => {
                        if (sender.track) sender.track.stop();
                    });
                    this.pc.close();
                    this.pc = null;
                }
            }
        }

        video2.srcObject = null;
    }

    onmjpeg() {
        this.ondata = data => {
            this.video.controls = false;
            this.video.poster = 'data:image/jpeg;base64,' + VideoRTC.btoa(data);
        };

        this.send({type: 'mjpeg'});
    }

    onhls() {
        this.onmessage['hls'] = msg => {
            if (msg.type !== 'hls') return;

            const url = 'http' + this.wsURL.substring(2, this.wsURL.indexOf('/ws')) + '/hls/';
            const playlist = msg.value.replace('hls/', url);
            this.video.src = 'data:application/vnd.apple.mpegurl;base64,' + btoa(playlist);
            this.play();
        };

        this.send({type: 'hls', value: this.codecs(type => this.video.canPlayType(type))});
    }

    onmp4() {
        /** @type {HTMLCanvasElement} **/
        const canvas = document.createElement('canvas');
        /** @type {CanvasRenderingContext2D} */
        let context;

        /** @type {HTMLVideoElement} */
        const video2 = document.createElement('video');
        video2.autoplay = true;
        video2.playsInline = true;
        video2.muted = true;

        video2.addEventListener('loadeddata', () => {
            if (!context) {
                canvas.width = video2.videoWidth;
                canvas.height = video2.videoHeight;
                context = canvas.getContext('2d');
            }

            context.drawImage(video2, 0, 0, canvas.width, canvas.height);

            this.video.controls = false;
            this.video.poster = canvas.toDataURL('image/jpeg');
        });

        this.ondata = data => {
            video2.src = 'data:video/mp4;base64,' + VideoRTC.btoa(data);
        };

        this.send({type: 'mp4', value: this.codecs(type => this.video.canPlayType(type))});
    }

    static btoa(buffer) {
        const bytes = new Uint8Array(buffer);
        const len = bytes.byteLength;
        let binary = '';
        for (let i = 0; i < len; i++) {
            binary += String.fromCharCode(bytes[i]);
        }
        return window.btoa(binary);
    }
}

class MSEPlayer {
    /**
     * @param {HTMLVideoElement} video
     * @param {object} callbacks
     * @param {() => boolean} callbacks.isActive
     * @param {(handler: (data: ArrayBuffer) => void) => boolean} callbacks.isCurrent
     * @param {(isTypeSupported: (mimeType: string) => boolean) => void} callbacks.onOpen
     * @param {(error: unknown) => void} callbacks.onError
     */
    constructor(video, {isActive, isCurrent, onOpen, onError}) {
        this.video = video;
        this.isActive = isActive;
        this.isCurrent = isCurrent;
        this.onError = onError;

        const ua = window.navigator.userAgent;
        this.webkit = /AppleWebKit/.test(ua) && !/(Chrome|Chromium|Edg|OPR)\//.test(ua);

        /** @type {MediaSource} */
        let ms;
        if ('ManagedMediaSource' in window) {
            const MediaSourceClass = window.ManagedMediaSource;
            ms = new MediaSourceClass();
            ms.addEventListener('sourceopen', () => {
                if (isActive()) onOpen(MediaSourceClass.isTypeSupported);
            }, {once: true});

            video.disableRemotePlayback = true;
            video.srcObject = ms;
        } else {
            const MediaSourceClass = window.MediaSource;
            ms = new MediaSourceClass();
            const url = URL.createObjectURL(ms);
            ms.addEventListener('sourceopen', () => {
                URL.revokeObjectURL(url);
                if (isActive()) onOpen(MediaSourceClass.isTypeSupported);
            }, {once: true});

            video.src = url;
            video.srcObject = null;
        }

        this.mediaSource = ms;
        if (!this.webkit) video.playbackRate = 1;
    }

    get isOpen() {
        return this.mediaSource.readyState === 'open';
    }

    /**
     * @param {string} mimeType
     * @returns {(data: ArrayBuffer) => void}
     */
    createDataHandler(mimeType) {
        const sb = this.mediaSource.addSourceBuffer(mimeType);
        // In segments mode, MSE uses timestamps from the fMP4 fragments.
        sb.mode = 'segments';

        // Safari's native controls show a live label for an unbounded stream.
        if (this.webkit) this.mediaSource.duration = Infinity;

        const active = () => this.isActive() && this.isOpen;
        // Keep incoming WebSocket buffers in arrival order while an append or
        // removal is pending. The byte limit applies to this queue.
        const maxPendingBytes = 8 * 1024 * 1024;
        /** @type {ArrayBuffer[]} */
        let pending = [];
        let pendingBytes = 0;
        // Keep the rejected append separately so it can run first after eviction.
        /** @type {ArrayBuffer|Uint8Array|null} */
        let retry = null;

        /** @param {ArrayBuffer|Uint8Array} data */
        const append = data => {
            try {
                sb.appendBuffer(data);
            } catch (e) {
                if (e.name !== 'QuotaExceededError') throw e;

                // Keep the same history margin as normal trimming, because
                // removal can extend to the next keyframe.
                const ranges = sb.buffered;
                const cutoff = this.video.currentTime - 15;
                if (!ranges.length || cutoff <= ranges.start(0)) throw e;

                // Removal is asynchronous. Retry from its updateend event.
                sb.remove(0, cutoff);
                retry = data;
            }
        };

        /** @param {ArrayBuffer} data */
        const ondata = data => {
            if (!active() || !data.byteLength) return;

            // SourceBuffer operations are asynchronous and cannot overlap.
            if (!sb.updating && !retry && !pending.length) {
                try {
                    append(data);
                } catch (e) {
                    this.onError(e);
                }
                return;
            }

            if (pendingBytes + data.byteLength > maxPendingBytes) {
                this.onError('MSE pending fragment limit exceeded');
                return;
            }
            pending.push(data);
            pendingBytes += data.byteLength;
        };

        // Asynchronous parser errors also require a fresh MSE session.
        sb.addEventListener('error', () => {
            // The MediaSource may already be closed after a parser error.
            if (this.isActive() && this.isCurrent(ondata)) {
                this.onError('MSE SourceBuffer error');
            }
        });
        // Both appendBuffer() and remove() finish with updateend.
        sb.addEventListener('updateend', () => {
            // Another mode can replace the WebSocket data handler before updateend.
            if (!active() || sb.updating || !this.isCurrent(ondata)) return;

            try {
                if (retry) {
                    const data = retry;
                    retry = null;
                    // Retry directly. The outer catch reconnects if it fails.
                    sb.appendBuffer(data);
                    return;
                }

                this.updatePlayback(sb);
                if (sb.updating || !pending.length) return;

                // Batch queued fragments in one append, reusing the original
                // WebSocket buffer when there is only one.
                /** @type {ArrayBuffer|Uint8Array} */
                let data = pending[0];
                if (pending.length > 1) {
                    data = new Uint8Array(pendingBytes);
                    let offset = 0;
                    for (const fragment of pending) {
                        data.set(new Uint8Array(fragment), offset);
                        offset += fragment.byteLength;
                    }
                }

                pending = [];
                pendingBytes = 0;
                append(data);
            } catch (e) {
                this.onError(e);
            }
        });

        // Simulate limited network bandwidth for testing.
        // const handler = ondata;
        // const bandwidth = 2 * 1024 * 1024; // bytes per second
        // let nextTime = performance.now();
        //
        // ondata = data => {
        //     const now = performance.now();
        //     nextTime = Math.max(now, nextTime);
        //     nextTime += data.byteLength / bandwidth * 1000;
        //     setTimeout(() => handler(data), nextTime - now);
        // };

        return ondata;
    }

    /** @param {SourceBuffer} sb */
    updatePlayback(sb) {
        const ranges = sb.buffered;
        if (!ranges.length) return;

        const video = this.video;
        const start = ranges.start(0);
        const end = ranges.end(ranges.length - 1);
        // Keep 15 seconds behind the playhead and roughly 30 seconds from the
        // live edge during long pauses or lag. Removal can reach the next keyframe.
        const cutoff = Math.max(end - 30, Math.min(end, video.currentTime) - 15);
        // Trim in batches and let the next updateend resume appending.
        if (cutoff > start + 5) {
            sb.remove(start, cutoff);
            return;
        }

        this.mediaSource.setLiveSeekableRange(start, end);
        if (video.paused || video.seeking) return;

        // Recover to an actual buffered range, including after a timestamp gap.
        for (let i = 0; i < ranges.length; i++) {
            if (video.currentTime < ranges.start(i)) {
                video.currentTime = ranges.start(i);
                break;
            }
            if (video.currentTime < ranges.end(i)) break;
        }

        const gap = end - video.currentTime;

        // WebKit may stutter if playbackRate changes. Seek only when far behind.
        if (this.webkit) {
            if (gap > 5) {
                video.currentTime = Math.max(ranges.start(ranges.length - 1), end - 1);
            }
            return;
        }

        if (gap > 2) {
            video.playbackRate = 1.1;
        } else if (gap < 1) {
            video.playbackRate = 1;
        }
    }
}
