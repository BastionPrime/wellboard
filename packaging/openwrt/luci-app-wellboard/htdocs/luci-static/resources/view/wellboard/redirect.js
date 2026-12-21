'use strict';
'require view';

const tag = 'wellboard-client';
const base = '/wellboard/';

// Chromium does not register @font-face declared inside a shadow root.
function registerFonts(css, signal) {
    for (const rule of css.sheet.cssRules) {
        if (rule.type !== CSSRule.FONT_FACE_RULE) continue;
        const style = rule.style;
        const src = style.getPropertyValue('src').match(/url\(["']?(?:\.\/)?(golos-text-[\w-]+\.woff2)["']?\)/);
        if (!src) continue;
        const url = new URL(src[1], css.href);
        const font = new FontFace('Golos Text Variable', 'url(' + url.href + ')', {
            weight: style.fontWeight, unicodeRange: style.unicodeRange, display: 'swap'
        });
        document.fonts.add(font);
        signal.addEventListener('abort', () => document.fonts.delete(font), { once: true });
    }
}

if (!customElements.get(tag)) {
    customElements.define(tag, class extends HTMLElement {
        constructor() {
            super();
            this.attachShadow({ mode: 'open' });
        }

        async connectedCallback() {
            const run = this.run = new AbortController();
            const root = this.shadowRoot;
            const message = E('p', { role: 'status' }, _('Loading…'));
            root.replaceChildren(message);
            try {
                const response = await fetch(base + 'wellboard.json', {
                    cache: 'no-store', signal: run.signal, redirect: 'error'
                });
                if (!response.ok) throw Error();
                const manifest = await response.json();
                if (run.signal.aborted) return;
                const entry = manifest['src/mount.ts'].file;
                const style = manifest['style.css'].file;
                if (!/^assets\/mount-[\w-]+\.js$/.test(entry) ||
                    !/^assets\/style-[\w-]+\.css$/.test(style)) throw Error();
                const css = E('link', { rel: 'stylesheet', href: base + style });
                const loaded = new Promise((resolve, reject) => {
                    css.onload = resolve;
                    css.onerror = reject;
                    run.signal.addEventListener('abort', reject, { once: true });
                });
                root.append(css);
                const [app] = await Promise.all([import(base + entry), loaded]);
                if (run.signal.aborted) return;
                registerFonts(css, run.signal);
                const target = E('div');
                message.replaceWith(target);
                this.dispose = app.mount(target);
            } catch (_) {
                if (run.signal.aborted) return;
                root.replaceChildren(E('p', { role: 'alert' },
                    'WellBoard: не удалось загрузить интерфейс. Обновите страницу LuCI.'));
            }
        }

        disconnectedCallback() {
            this.run?.abort();
            this.dispose?.();
            this.dispose = null;
            this.shadowRoot.replaceChildren();
        }
    });
}

return view.extend({
    render: function () {
        return E(tag);
    },
    handleSaveApply: null,
    handleSave: null,
    handleReset: null
});
