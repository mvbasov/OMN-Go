(function () {
    const preview = document.getElementById('omn-preview');
    if (!preview || preview.dataset.incomingReady) return;
    preview.dataset.incomingReady = '1';
    let generation = 0, expiry, refresh, busy = false, previous = '';

    function clear() {
        previous = '';
        clearTimeout(expiry);
        clearTimeout(refresh);
        preview.querySelectorAll('.omn-incoming-delete').forEach(button => {
            button.parentElement.classList.remove('omn-with-trash');
            button.remove();
        });
    }

    async function move(row, mark) {
        if (busy) return;
        busy = true;
        try {
            const res = await fetch('/api/delete/read', {
                method:'POST', body:JSON.stringify({name:row.name, incomingRow:row.id})
            });
            if (!res.ok) throw new Error((await res.json()).error);
            const bytes = await res.arrayBuffer();
            const digest = await OMN.sha256(bytes);
            const message = 'Move this file to Trash?\n\n' + row.name + '\n' + bytes.byteLength +
                ' bytes' + (mark ? '\n' + mark : '') +
                '\n\nThis removes the entire entry from Incoming notes. An installed copy stays in place.' +
                '\nGit sync can remove the file from other devices.';
            if (!await window.omnConfirm(message, 'Move to trash', 'Cancel')) return;
            const token = await OMN.deletePrepare(row.name, digest, row.id);
            const result = await OMN.deleteConfirm(row.name, token);
            if (result.warning) await window.omnAlert(result.warning);
            window.location.reload();
        } catch (e) {
            await window.omnAlert(e.message || 'Check the file and Trash before you try again.');
        } finally {
            busy = false;
            update();
        }
    }

    function addButtons(rows) {
        const byTarget = new Map();
        for (const row of rows) {
            const target = row.name.startsWith('md/') ?
                row.name.slice('md/incoming/'.length, -3) + '.html' : '/' + row.name.slice(5);
            byTarget.set(row.when + '\n' + target, row);
        }
        for (const stamp of preview.querySelectorAll('li .omn-incoming-when')) {
            const parent = stamp.parentElement;
            if (parent.firstElementChild !== stamp) continue;
            const link = stamp.nextElementSibling;
            if (!link || link.tagName !== 'A') continue;
            let target;
            try { target = decodeURIComponent(link.getAttribute('href')); } catch (_) { continue; }
            const row = byTarget.get(stamp.textContent + '\n' + target);
            if (!row) continue;
            const button = document.createElement('button');
            button.className = 'omn-incoming-delete';
            button.type = 'button';
            button.title = 'Move to trash · ' + row.name;
            button.setAttribute('aria-label', button.title);
            const icon = document.createElement('i');
            icon.className = 'material-icons';
            icon.setAttribute('aria-hidden', 'true');
            icon.textContent = 'delete';
            button.appendChild(icon);
            const mark = link.nextElementSibling;
            button.addEventListener('click', () => move(row, mark && mark.textContent));
            parent.classList.add('omn-with-trash');
            parent.insertBefore(button, stamp);
        }
    }

    async function update() {
        const id = ++generation;
        clearTimeout(refresh);
        if (document.hidden) return clear();
        const start = Date.now();
        try {
            const res = await fetch('/api/delete/status?incoming=1', {cache:'no-store'});
            if (!res.ok) throw new Error();
            const state = await res.json();
            if (id !== generation || document.hidden) return;
            const left = state.remainingMs - (Date.now() - start);
            if (!(left > 0)) return clear();
            const rows = state.rows || [];
            const key = rows.map(row => row.id).sort().join(',');
            if (key !== previous) {
                clear();
                addButtons(rows);
                previous = key;
            }
            clearTimeout(expiry);
            expiry = setTimeout(clear, left);
            if (left > 5000) refresh = setTimeout(update, 5000);
        } catch (_) {
            if (id === generation) clear();
        }
    }
    if (typeof BroadcastChannel !== 'undefined') {
        const channel = new BroadcastChannel('omn-delete');
        channel.onmessage = update;
        window.addEventListener('pagehide', () => channel.close(), {once:true});
    }
    document.addEventListener('visibilitychange', update);
    window.addEventListener('pageshow', update);
    window.addEventListener('focus', update);
    update();
})();
