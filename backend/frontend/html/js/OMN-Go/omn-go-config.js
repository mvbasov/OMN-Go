// --- The Config page ---
//
// Every setting screen of OMN-Go is in this file: the navigation, the
// unsaved-changes mark, the reveal of each secret, and the save.
//
// WHY IT IS A FILE OF ITS OWN. Each note carries a copy of the shell of
// index.html. Code in omn-go-core.js or omn-go-api.js would thus reach each
// note, and only ONE page runs this code. config_page.html
// loads this file, and no other page does.
//
// IT NEEDS NO file: GUARD, unlike omn-go-api.js. The Config page is
// dynamic. serveConfigPage renders it for each request and writes no
// html/Config.html, thus no export and no git sync ever carries it.
// TestBaseline_ServeHTMLPageDispatch holds that rule. A page opened from
// disk therefore never loads this file.
//
// IT LOADS AFTER omn-go-core.js AND omn-go-api.js. The script element is
// in the body of config_page.html, and those two are in the head of the
// shell. The globals of both are there before the first line below runs.

// --- Config page: menu navigation + unsaved-changes tracking ---
//
// The config form itself is untouched. Each settings group is a show and
// hide .omn-config-screen block inside the ONE <form>. FormData(form) in
// the config-save action below thus still collects every field, whatever
// screen is open. A no-op on a page with no #omn-config-form.
document.addEventListener("DOMContentLoaded", () => {
    const form = document.getElementById('omn-config-form');
    if (!form) return;
    const panel = form.closest('.omn-card') || document;
    const menu = document.getElementById('omn-config-menu');
    const screens = panel.querySelectorAll('.omn-config-screen');

    // -- Navigation --
    //
    // Driven by the URL hash, and not by plain click handlers, thus the
    // hardware Back button of Android works. MainActivity.onBackPressed
    // forwards Back to webView.goBack() whenever there is history, and each
    // hash change is a history entry. Back therefore walks from a sub-screen
    // to the menu, and then to whatever page preceded Config. That matches
    // what a native settings screen does. Back in a desktop browser behaves
    // the same way for free.
    const HASH_PREFIX = 'cfg-';

    function currentScreen() {
        const h = (window.location.hash || '').replace(/^#/, '');
        return h.indexOf(HASH_PREFIX) === 0 ? h.slice(HASH_PREFIX.length) : '';
    }

    function applyHash() {
        const want = currentScreen();
        let matched = false;
        screens.forEach(s => {
            // The menu block has no data-screen attribute. It is the
            // fallback shown when the hash names no known sub-screen.
            const name = s.getAttribute('data-screen');
            const active = !!name && name === want;
            s.classList.toggle('omn-active', active);
            if (active) matched = true;
        });
        if (menu) menu.classList.toggle('omn-active', !matched);
        // A sub-screen replaces the menu at the top of the panel, so start
        // it at the top instead of inheriting the menu's scroll offset.
        window.scrollTo(0, 0);
    }

    panel.querySelectorAll('[data-goto]').forEach(btn => {
        btn.addEventListener('click', () => {
            window.location.hash = HASH_PREFIX + btn.getAttribute('data-goto');
        });
    });
    panel.querySelectorAll('[data-back]').forEach(btn => {
        // history.back(), and not a clear of the hash. A return to the menu
        // thus consumes the history entry, and it does not add another one.
        // Back would otherwise bounce between the menu and the sub-screen.
        btn.addEventListener('click', () => window.history.back());
    });

    window.addEventListener('hashchange', applyHash);
    applyHash();

    // -- Unsaved-changes tracking --
    //
    // Mirrors the dirty and clean dot in omn-go-editor.js. Any input or
    // change anywhere in the form marks dirty. beforeunload then covers
    // every way of leaving, because this is a real full-page load and not an
    // SPA. Those ways are a link followed, a browser Back out of the page,
    // and a tab closed.
    //
    // A move between sub-screens changes the hash alone, thus it never
    // triggers the prompt. The config-save action calls
    // window.configMarkClean() before its reload paths, thus a successful
    // save does not prompt.
    const dots = panel.querySelectorAll('.omn-config-dirty-dot');
    const labels = panel.querySelectorAll('.omn-config-dirty-indicator .omn-config-dirty-label');
    const menuBanner = document.getElementById('omn-config-menu-dirty');
    let dirty = false;

    function markDirty() {
        if (dirty) return;
        dirty = true;
        dots.forEach(d => d.classList.add('omn-dirty'));
        labels.forEach(l => { l.textContent = 'Unsaved changes'; });
        if (menuBanner) menuBanner.hidden = false;
    }
    window.configMarkClean = function() {
        dirty = false;
        dots.forEach(d => d.classList.remove('omn-dirty'));
        labels.forEach(l => { l.textContent = ''; });
        if (menuBanner) menuBanner.hidden = true;
    };

    form.addEventListener('input', markDirty);
    form.addEventListener('change', markDirty);

    window.addEventListener('beforeunload', function(e) {
        if (dirty) { e.preventDefault(); e.returnValue = ''; }
    });
});

// --- The secrets of the Config page ---
//
// The Config page renders each password box and each SSH key box
// EMPTY. The compiled HTML thus holds no secret, and a reader of the
// storage directory finds none there. See the banner of gitServerView
// in backend/internal/app/config_page.go.
//
// An empty box must therefore mean "keep the stored value", and not
// "clear the stored value". The two rules below give that meaning:
//
//   1. A box that carries data-secret gets data-dirty="1" when the
//      reader types in it.
//   2. The config-save action removes each data-secret box that is not
//      dirty from the FormData. handleConfig then sees no such field and
//      keeps the stored value. See configFieldSent.
//
// A reader who empties a box by hand makes it dirty, thus an empty
// value reaches the server and clears the stored value. That is the
// behavior that a person expects.
//
// The config-reveal action fills each box from GET /api/config, which is admin
// only. It sets no dirty flag, thus a reveal alone changes nothing.

function secretFields(form) {
    return form.querySelectorAll('[data-secret]');
}

// secretValue finds one secret in the answer of GET /api/config.
// The name of the box is the key, and a git field carries its slot
// number, for example git_key_2.
function secretValue(cfg, name) {
    if (name === 'admin_password') return cfg.admin_password || '';
    const git = /^git_(key|pass)_(\d+)$/.exec(name);
    if (git) {
        const slot = (cfg.git_servers || [])[Number(git[2])];
        if (!slot) return '';
        return (git[1] === 'key' ? slot.ssh_key_data : slot.password) || '';
    }
    return '';
}

// The reveal button of a settings screen. See OMN.action in omn-go-core.js.
window.OMN.action('config-reveal', async function (btn) {
    const form = document.getElementById('omn-config-form');
    if (!form || !btn) return;
    const label = btn.querySelector('[data-reveal-label]');
    const icon = btn.querySelector('.material-icons');
    const boxes = secretFields(form);

    if (btn.dataset.shown === '1') {
        boxes.forEach(function (el) {
            if (el.dataset.dirty === '1') return;
            el.value = '';
            if (el.tagName === 'INPUT') el.type = 'password';
        });
        btn.dataset.shown = '';
        if (icon) icon.textContent = 'visibility';
        if (label) label.textContent = btn.dataset.showLabel || label.textContent;
        return;
    }

    let cfg;
    try {
        const res = await fetch('/api/config');
        if (res.status === 401 || res.status === 403) {
            await window.omnAlert('Log in as admin on a note page to read the passwords.');
            return;
        }
        if (!res.ok) { await window.omnAlert('Could not read the configuration: ' + res.status); return; }
        cfg = await res.json();
    } catch (e) {
        await window.omnAlert('Network error: ' + e);
        return;
    }

    // Filling a box with JavaScript raises no input event, thus this
    // marks nothing dirty and config-save still sends nothing.
    boxes.forEach(function (el) {
        if (el.dataset.dirty === '1') return;
        el.value = secretValue(cfg, el.dataset.secret);
        if (el.tagName === 'INPUT') el.type = 'text';
    });
    btn.dataset.shown = '1';
    if (icon) icon.textContent = 'visibility_off';
    if (label) {
        btn.dataset.showLabel = label.textContent;
        label.textContent = 'Hide';
    }
});

document.addEventListener('DOMContentLoaded', function () {
    const form = document.getElementById('omn-config-form');
    if (!form) return;
    secretFields(form).forEach(function (el) {
        el.addEventListener('input', function () { el.dataset.dirty = '1'; });
    });
});

// Each Save button of the page. See OMN.action in omn-go-core.js.
window.OMN.action('config-save', async function () {
    const form = document.getElementById('omn-config-form');
    if (!form) { await window.omnAlert('The configuration form is not on the page.'); return; }
    const fd = new FormData(form);
    // A secret box that the reader did not touch carries no meaning,
    // thus it must not reach the server at all. See the note above.
    secretFields(form).forEach(function (el) {
        if (el.dataset.dirty !== '1' && el.name) fd.delete(el.name);
    });
    try {
        const res = await fetch('/api/config', { method: 'POST', body: fd });
        if (res.ok) {
            // Config is now persisted on the server. Clear the dirty flag
            // before either reload path below, thus the save does not at
            // once re-trigger its own "leave site?" prompt.
            if (window.configMarkClean) window.configMarkClean();
            const body = await res.text();
            if (body === 'RestartRequired') {
                // ShareLAN changed: the listen socket is bound once at
                // startup, so the server must fully restart to rebind.
                await window.omnAlert('LAN sharing changed. The application restarts to apply the change.\n\nDesktop: this page loads again after a few seconds.\nAndroid: the app closes. Open it again.');
                try { await fetch('/api/restart', { method: 'POST' }); } catch (e) { /* connection drops as the server exits - expected */ }
                // Desktop: the replacement process is up within ~1-3s
                // (bind retry included); reload to reconnect. On
                // Android the whole app process exits before this
                // timer matters.
                setTimeout(function(){ window.location.reload(); }, 3000);
                return;
            }
            window.omnNoticeAfterLoad('Configuration saved.');
            window.location.reload();
        } else {
            let msg = await res.text();
            await window.omnAlert('Could not save the configuration: ' + msg);
        }
    } catch (e) {
        await window.omnAlert('Network error: ' + e);
    }
});

document.addEventListener('DOMContentLoaded', () => {
    const field = key => document.getElementById('omn-delete-' + key);
    if (!field('menu')) return;
    let timer, revision, request = 0;
    function addDirectory(value) {
        const input = document.createElement('input');
        input.className = 'omn-config-input';
        input.name = 'dir';
        input.value = value;
        input.placeholder = 'html/projects/demo';
        input.setAttribute('aria-label', 'Directory');
        field('dirs').appendChild(input);
        return input;
    }
    function showGroups(state) {
        const groups = field('groups');
        if (revision === state.revision && groups.children.length) return;
        revision = state.revision;
        groups.textContent = '';
        field('dirs').textContent = '';
        const selected = state.scopes || [];
        state.groups.forEach((g, index) => {
            const row = document.createElement('label');
            row.className = 'omn-trash-row';
            const check = document.createElement('input');
            check.type = 'checkbox';
            check.name = 'group';
            check.value = String(index);
            check.checked = selected.some(s => s.label === g.label && s.dir === g.dir);
            row.appendChild(check);
            row.appendChild(document.createTextNode(g.label + ' · ' + g.dir + '/ (' + g.extensions.join(', ') + ')'));
            groups.appendChild(row);
        });
        selected.filter(g => g.label === 'Directory').forEach(g => addDirectory(g.dir));
    }
    async function update(remove) {
        const id = ++request;
        const restrict = typeof remove === 'string';
        try {
            const res = await fetch('/api/delete/' + (restrict ? 'restrict' : 'status'),
                restrict ? {method:'POST', body:new URLSearchParams({remove})} : {cache:'no-store'});
            if (!res.ok) throw new Error('Cannot read the file permissions.');
            const state = await res.json();
            if (id !== request) return;
            field('menu').hidden = false;
            showGroups(state);
            const active = field('active');
            active.textContent = '';
            (state.scopes || []).forEach(g => {
                const row = document.createElement('p');
                row.textContent = g.dir + '/ · ' + (g.extensions || ['All eligible files']).join(', ') + ' ';
                const button = document.createElement('button');
                button.type = 'button';
                button.className = 'omn-btn';
                button.textContent = 'Remove';
                button.onclick = () => update(g.dir);
                row.appendChild(button);
                active.appendChild(row);
            });
            if (restrict && typeof BroadcastChannel !== 'undefined') {
                const channel = new BroadcastChannel('omn-delete');
                channel.postMessage('refresh');
                channel.close();
            }
            const until = Date.now() + state.remainingMs;
            clearInterval(timer);
            function tick() {
                const secs = Math.max(0, Math.ceil((until - Date.now()) / 1000));
                const text = secs ? Math.floor(secs / 60) + ' min ' + secs % 60 + ' s remaining' : 'Off';
                field('time').textContent = field('state').textContent = text;
                field('off').hidden = !secs;
                if (!secs) {
                    active.textContent = '';
                    clearInterval(timer);
                }
            }
            timer = setInterval(tick, 1000);
            tick();
        } catch (e) {
            if (id === request) {
                clearInterval(timer);
                field('time').textContent = field('state').textContent = 'Permissions unavailable';
            }
        }
    }
    field('add').onclick = () => addDirectory('').focus();
    field('off').onclick = () => update('');
    window.addEventListener('pageshow', () => update());
    document.addEventListener('visibilitychange', () => { if (!document.hidden) update(); });
    window.addEventListener('hashchange', () => { if (location.hash === '#cfg-deletion') update(); });
    update();
});
