// ===================================================================
// embed.js — A shared snippet inside another site's iframe (/embed/{shareId})
// ===================================================================
// Readers can edit the code and run it; edits stay in this page and are
// never saved (the page has no access to anyone's account). Code only runs
// in the browser with Pyodide.
// ===================================================================

document.addEventListener('DOMContentLoaded', async function () {
    if (!document.getElementById('embed')) return; // the "not available" page

    const ui = {
        code: document.getElementById('shared-code'),
        editor: document.getElementById('editor-container'),
        runBtn: document.getElementById('run-btn'),
        resetBtn: document.getElementById('reset-btn'),
        output: document.getElementById('output'),
        outputContainer: document.getElementById('output-container'),
        statusText: document.getElementById('status-text'),
        execTime: document.getElementById('exec-time'),
    };
    const original = ui.code.textContent;
    let editorReady = false;

    const currentCode = () => (editorReady ? getEditorCode() : original);

    function appendOutput(text, kind) {
        const span = document.createElement('span');
        span.className = `output-${kind}`;
        span.textContent = text;
        ui.output.appendChild(span);
        ui.outputContainer.scrollTop = ui.outputContainer.scrollHeight;
    }

    const runner = new PyodideRunner({
        onOutput: appendOutput,
        onStatus: (message) => { ui.statusText.textContent = message; },
    });

    async function run() {
        if (runner.isRunning) return;
        if (typeof WebAssembly === 'undefined') {
            ui.output.replaceChildren();
            appendOutput("❌ This browser can't run Python (no WebAssembly support).\n", 'error');
            return;
        }

        ui.runBtn.disabled = true;
        ui.runBtn.querySelector('span').textContent = 'Running...';
        ui.output.replaceChildren();
        ui.execTime.style.display = 'none';
        ui.statusText.textContent = 'Loading Python...';

        let started = 0;
        try {
            await runner.load();
            ui.statusText.textContent = '';
            started = performance.now();
            await runner.run(currentCode());
        } catch (err) {
            appendOutput(`❌ Couldn't load Python: ${err.message}\n`, 'error');
            ui.statusText.textContent = '';
        } finally {
            ui.runBtn.disabled = false;
            ui.runBtn.querySelector('span').textContent = 'Run';
            if (started) {
                ui.execTime.textContent = `${((performance.now() - started) / 1000).toFixed(2)}s`;
                ui.execTime.style.display = 'inline-block';
            }
        }
    }

    ui.runBtn.addEventListener('click', run);
    ui.resetBtn.addEventListener('click', () => {
        setEditorCode(original);
        ui.resetBtn.hidden = true;
    });
    document.addEventListener('keydown', (e) => {
        if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
            e.preventDefault();
            run();
        }
    });

    try {
        await initEditor('editor-container', { value: original });
        ui.code.hidden = true;
        ui.editor.hidden = false;
        editorReady = true;
        const editor = getEditorInstance();
        editor.updateOptions({ lineNumbersMinChars: 3, fontSize: 13, lineHeight: 20 });
        editor.layout();
        editor.onDidChangeModelContent(() => {
            ui.resetBtn.hidden = editor.getValue() === original;
        });
    } catch (err) {
        console.error('Editor failed to load:', err);
    }
});
