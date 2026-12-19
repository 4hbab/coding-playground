// ===================================================================
// share-page.js — The public page of a shared snippet (/s/{shareId})
// ===================================================================
// The server renders the code into <pre id="shared-code">, so the page is
// readable even if the editor fails to load. Once Monaco is ready we show
// the code in a read-only editor instead.
//
// Code only runs in the browser (Pyodide). Shared pages never call the
// server's /api/execute, so a popular link can't use up the server.
// ===================================================================

document.addEventListener('DOMContentLoaded', async function () {
    initThemeToggle();
    restoreTheme();

    if (!document.getElementById('share-page')) return; // the "link doesn't work" page

    const ui = {
        code: document.getElementById('shared-code'),
        editor: document.getElementById('editor-container'),
        runBtn: document.getElementById('run-btn'),
        clearBtn: document.getElementById('clear-btn'),
        copyBtn: document.getElementById('copy-code-btn'),
        output: document.getElementById('output'),
        outputContainer: document.getElementById('output-container'),
        status: document.getElementById('status-indicator'),
        statusText: document.getElementById('status-text'),
        execTime: document.getElementById('exec-time'),
    };
    const code = ui.code.textContent;

    function setStatus(state, text) {
        ui.status.className = `status-indicator ${state}`;
        ui.statusText.textContent = text;
    }

    function clearOutput() {
        ui.output.replaceChildren();
        ui.execTime.style.display = 'none';
    }

    function appendOutput(text, kind) {
        const span = document.createElement('span');
        span.className = `output-${kind}`;
        span.textContent = text;
        ui.output.appendChild(span);
        ui.outputContainer.scrollTop = ui.outputContainer.scrollHeight;
    }

    function showToast(message, type) {
        document.querySelector('.toast')?.remove();
        const toast = document.createElement('div');
        toast.className = `toast ${type}`;
        toast.textContent = type === 'success' ? `✅ ${message}` : `⚠️ ${message}`;
        document.body.appendChild(toast);
        setTimeout(() => toast.remove(), 3000);
    }

    const runner = new PyodideRunner({
        onOutput: appendOutput,
        onStatus: (message) => setStatus('loading', message),
    });

    async function run() {
        if (runner.isRunning) return;
        if (typeof WebAssembly === 'undefined') {
            showToast("This browser can't run Python (no WebAssembly support)", 'error');
            return;
        }

        ui.runBtn.disabled = true;
        ui.runBtn.classList.add('running');
        ui.runBtn.querySelector('span').textContent = 'Running...';
        clearOutput();
        setStatus('loading', 'Loading Python...');

        let started = 0;
        try {
            await runner.load();
            setStatus('loading', 'Running...');
            started = performance.now();
            await runner.run(code);
            setStatus('ready', 'Ready');
        } catch (err) {
            appendOutput(`❌ Couldn't load Python: ${err.message}\n`, 'error');
            setStatus('error', 'Error');
        } finally {
            ui.runBtn.disabled = false;
            ui.runBtn.classList.remove('running');
            ui.runBtn.querySelector('span').textContent = 'Run';
            if (started) {
                ui.execTime.textContent = `${((performance.now() - started) / 1000).toFixed(2)}s`;
                ui.execTime.style.display = 'inline-block';
            }
        }
    }

    ui.runBtn.addEventListener('click', run);
    ui.clearBtn.addEventListener('click', clearOutput);
    ui.copyBtn.addEventListener('click', async () => {
        try {
            await navigator.clipboard.writeText(code);
            showToast('Code copied', 'success');
        } catch (err) {
            showToast("Couldn't copy: select the code and copy it instead", 'error');
        }
    });
    document.addEventListener('keydown', (e) => {
        if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
            e.preventDefault();
            run();
        }
    });

    // Swap the plain-text code for a read-only editor. If Monaco can't load,
    // the plain text stays and everything else still works.
    try {
        await initEditor('editor-container', { value: code, readOnly: true });
        ui.code.hidden = true;
        ui.editor.hidden = false;
        getEditorInstance().layout(); // it was created while hidden, at zero size
    } catch (err) {
        console.error('Editor failed to load:', err);
    }
});
