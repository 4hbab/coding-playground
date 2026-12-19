// ===================================================================
// app.js — Main Application Controller
// ===================================================================
// This is the orchestrator — it wires together the editor, Python runner,
// snippet manager, and all UI interactions.
//
// ARCHITECTURE:
// - editor.js    → Monaco Editor (code input)
// - pyodide-worker.js → Web Worker (Python execution in the browser)
// - server-runner.js → Server API (Python execution in a Docker sandbox)
// - snippets.js  → Server API (save/load snippets via fetch)
// - app.js       → THIS FILE (glue + UI logic)
//
// The app follows a simple event-driven pattern:
// 1. User clicks a button → event listener fires
// 2. Event listener calls the appropriate module function
// 3. Module function does its work and returns a result
// 4. UI is updated based on the result
// ===================================================================

// === CONFIGURATION ===
const CONFIG = {
    EXECUTION_TIMEOUT: 10000,  // 10 seconds max for code execution
    WORKER_PATH: '/static/js/pyodide-worker.js',
};

// === STATE ===
let worker = null;          // Pyodide Web Worker instance
let isRunning = false;      // Whether code is currently executing
let isPyodideReady = false; // Whether Pyodide has finished loading
let executionTimer = null;  // Timeout timer for long-running code
let runTarget = 'browser';  // Where code runs: 'browser' (Pyodide) or 'server' (Docker)

// === DOM REFERENCES ===
// We cache DOM element references for performance (avoiding repeated lookups)
const elements = {};

function cacheElements() {
    elements.runBtn = document.getElementById('run-btn');
    elements.clearBtn = document.getElementById('clear-btn');
    elements.saveBtn = document.getElementById('save-btn');
    elements.saveBtnLabel = document.querySelector('#save-btn .btn-label');
    elements.saveAsBtn = document.getElementById('save-as-btn');
    elements.deleteBtn = document.getElementById('delete-btn');
    elements.output = document.getElementById('output');
    elements.outputContainer = document.getElementById('output-container');
    elements.loadingOverlay = document.getElementById('loading-overlay');
    elements.statusIndicator = document.getElementById('status-indicator');
    elements.statusText = document.getElementById('status-text');
    elements.execTime = document.getElementById('exec-time');
    elements.snippetSelect = document.getElementById('snippet-select');
    elements.shortcutsBtn = document.getElementById('shortcuts-btn');
    elements.shortcutsModal = document.getElementById('shortcuts-modal');
    elements.shortcutsClose = document.getElementById('shortcuts-close');
    elements.saveModal = document.getElementById('save-modal');
    elements.saveModalClose = document.getElementById('save-modal-close');
    elements.saveConfirm = document.getElementById('save-confirm');
    elements.saveCancel = document.getElementById('save-cancel');
    elements.snippetName = document.getElementById('snippet-name');
    elements.wasmError = document.getElementById('wasm-error');
    elements.runTarget = document.getElementById('run-target');
    elements.runTargetBtns = document.querySelectorAll('.run-target-btn');
    elements.shareBtn = document.getElementById('share-btn');
    elements.shareModal = document.getElementById('share-modal');
    elements.shareModalClose = document.getElementById('share-modal-close');
    elements.shareSnippetName = document.getElementById('share-snippet-name');
    elements.shareUrl = document.getElementById('share-url');
    elements.shareCopyUrl = document.getElementById('share-copy-url');
    elements.shareUnsavedNote = document.getElementById('share-unsaved-note');
    elements.shareEmbed = document.getElementById('share-embed');
    elements.shareSaveChanges = document.getElementById('share-save-changes');
    elements.shareHelpModal = document.getElementById('share-help-modal');
    elements.shareHelpTitle = document.getElementById('share-help-title');
    elements.shareHelpText = document.getElementById('share-help-text');
    elements.shareHelpSignin = document.getElementById('share-help-signin');
    elements.shareHelpAction = document.getElementById('share-help-action');
    elements.shareHelpDismiss = document.getElementById('share-help-dismiss');
    elements.shareHelpClose = document.getElementById('share-help-close');
    elements.shareCopyEmbed = document.getElementById('share-copy-embed');
    elements.shareOpen = document.getElementById('share-open');
    elements.shareStop = document.getElementById('share-stop');
}

// ===================================================================
// INITIALISATION
// ===================================================================

/**
 * Main initialisation — runs when the page loads.
 * Sets up all components in the correct order.
 */
document.addEventListener('DOMContentLoaded', async function () {
    // 1. Cache DOM elements
    cacheElements();

    // 2. Check WebAssembly support
    if (!checkWasmSupport()) return;

    // 3. Initialise the Monaco Editor
    try {
        await initEditor('editor-container');
    } catch (err) {
        console.error('Editor init failed:', err);
        showOutput(`⚠️ Failed to load code editor: ${err.message}`, 'error');
    }

    // 4. Start the Pyodide Web Worker
    initWorker();

    // 5. Set up event listeners
    setupEventListeners();

    // 6. Offer server-side execution if the server supports it
    await initRunTarget();

    // 7. Load saved snippets into the dropdown (async — fetches from server)
    await refreshSnippetList();

    // 8. Restore theme preference
    restoreTheme();

    // 9. Check authentication status (renders login button or avatar)
    await checkAuthStatus();

    // 10. Back from signing in? Put the code from before back in the editor.
    restoreDraft();

    // 11. Opened from a shared page's "Open in playground"? Load that code.
    await openForkFromURL();
    updateSaveState();
});

// ===================================================================
// WEBASSEMBLY SUPPORT CHECK
// ===================================================================

function checkWasmSupport() {
    if (typeof WebAssembly === 'undefined') {
        elements.wasmError.style.display = 'flex';
        document.querySelector('.playground-container').style.display = 'none';
        return false;
    }
    return true;
}

// ===================================================================
// PYODIDE WEB WORKER
// ===================================================================

/**
 * Creates and initialises the Pyodide Web Worker.
 *
 * WEB WORKERS:
 * - Run in a separate thread (don't block the UI)
 * - Communicate via postMessage/onmessage (no shared memory by default)
 * - Can be terminated (important for killing infinite loops!)
 * - Cannot access the DOM
 */
function initWorker() {
    setStatus('loading', 'Loading Python...');

    worker = new Worker(CONFIG.WORKER_PATH);

    // Handle messages FROM the worker
    worker.onmessage = function (event) {
        const { type, text, error, status, message } = event.data;

        switch (type) {
            case 'ready':
                isPyodideReady = true;
                // Pyodide loads in the background; don't overwrite a server run's output
                if (runTarget === 'browser' && !isRunning) {
                    setStatus('ready', 'Ready');
                    showOutput('✅ Python runtime loaded successfully!\n\n', 'success');
                }
                break;

            case 'status':
                if (runTarget === 'browser' && !isRunning) setStatus('loading', message);
                break;

            case 'started':
                // Execution has started — start the timeout timer
                startTimeout();
                break;

            case 'stdout':
                appendOutput(text + '\n', 'stdout');
                break;

            case 'stderr':
                appendOutput(text + '\n', 'stderr');
                break;

            case 'result':
                appendOutput(text + '\n', 'stdout');
                break;

            case 'error':
                appendOutput('❌ ' + error + '\n', 'error');
                break;

            case 'completed':
                finishExecution();
                break;
        }
    };

    // Handle worker errors (e.g., script load failure)
    worker.onerror = function (err) {
        console.error('Worker error:', err);
        setStatus('error', 'Worker Error');
        showOutput(`❌ Python worker error: ${err.message}\n`, 'error');
        isPyodideReady = false;
        finishExecution();
    };

    // Tell the worker to start loading Pyodide
    worker.postMessage({ type: 'init' });
}

// ===================================================================
// CODE EXECUTION
// ===================================================================

let executionStartTime = 0;

/**
 * Run the current code from the editor.
 */
function runCode() {
    if (isRunning) return;

    const code = getEditorCode();
    if (!code.trim()) {
        showToast('No code to run!', 'error');
        return;
    }

    if (runTarget === 'server') {
        runOnServer(code);
        return;
    }

    if (!isPyodideReady) {
        showToast('Python is still loading. Please wait...', 'error');
        return;
    }

    // Start execution
    isRunning = true;
    executionStartTime = performance.now();
    updateRunButton(true);
    setStatus('loading', 'Running...');
    showLoadingOverlay(true);
    clearOutput();

    // Send code to the worker
    worker.postMessage({ type: 'run', code: code });
}

/**
 * Run code on the server's Docker sandbox and show the result.
 * The server enforces its own time limit, so no client-side timer is needed.
 */
async function runOnServer(code) {
    isRunning = true;
    executionStartTime = performance.now();
    updateRunButton(true);
    setStatus('loading', 'Running on server...');
    showLoadingOverlay(true);
    clearOutput();

    const response = await executeOnServer(code);

    if (!response.ok) {
        appendOutput('❌ ' + response.error + '\n', 'error');
    } else {
        const { stdout, stderr, exitCode, truncated } = response.result;
        if (stdout) appendOutput(stdout, 'stdout');
        if (stderr) appendOutput(stderr, 'stderr');
        if (truncated) {
            appendOutput('\n✂️ Output was cut off because it went over the server\'s size limit.\n', 'error');
        }
        if (exitCode !== 0 && !stderr) {
            appendOutput(`\nProcess exited with code ${exitCode}.\n`, 'error');
        }
    }

    finishExecution();
}

/**
 * Start the execution timeout timer.
 * If code takes longer than CONFIG.EXECUTION_TIMEOUT, terminate the worker.
 */
function startTimeout() {
    clearTimeout(executionTimer);
    executionTimer = setTimeout(() => {
        if (isRunning) {
            // Kill the worker — this is the ONLY way to stop an infinite loop
            worker.terminate();

            appendOutput(
                `\n⏱️ Execution timed out after ${CONFIG.EXECUTION_TIMEOUT / 1000} seconds.\n` +
                'Your code may contain an infinite loop or very long computation.\n' +
                'Tip: Use loops with clear exit conditions.\n',
                'error'
            );

            finishExecution();

            // Restart the worker (the old one is dead)
            initWorker();
        }
    }, CONFIG.EXECUTION_TIMEOUT);
}

/**
 * Clean up after code execution completes (success or failure).
 */
function finishExecution() {
    clearTimeout(executionTimer);
    isRunning = false;
    updateRunButton(false);
    showLoadingOverlay(false);
    setStatus('ready', 'Ready');

    // Show execution time
    if (executionStartTime > 0) {
        const duration = ((performance.now() - executionStartTime) / 1000).toFixed(2);
        elements.execTime.textContent = `${duration}s`;
        elements.execTime.style.display = 'inline-block';
        executionStartTime = 0;
    }
}

// ===================================================================
// OUTPUT MANAGEMENT
// ===================================================================

function clearOutput() {
    elements.output.innerHTML = '';
    elements.execTime.style.display = 'none';
}

function showOutput(text, className) {
    clearOutput();
    appendOutput(text, className);
}

function appendOutput(text, className) {
    const span = document.createElement('span');
    span.className = `output-${className}`;
    span.textContent = text;
    elements.output.appendChild(span);

    // Auto-scroll to bottom
    elements.outputContainer.scrollTop = elements.outputContainer.scrollHeight;
}

// ===================================================================
// UI HELPERS
// ===================================================================

function updateRunButton(running) {
    if (running) {
        elements.runBtn.disabled = true;
        elements.runBtn.classList.add('running');
        elements.runBtn.querySelector('span').textContent = 'Running...';
    } else {
        elements.runBtn.disabled = false;
        elements.runBtn.classList.remove('running');
        elements.runBtn.querySelector('span').textContent = 'Run';
    }
}

function setStatus(state, text) {
    elements.statusIndicator.className = `status-indicator ${state}`;
    elements.statusText.textContent = text;
}

function showLoadingOverlay(show) {
    elements.loadingOverlay.style.display = show ? 'flex' : 'none';
}

/**
 * Show a toast notification.
 * @param {string} message
 * @param {'success'|'error'} type
 */
function showToast(message, type) {
    // Remove any existing toast
    const existing = document.querySelector('.toast');
    if (existing) existing.remove();

    const toast = document.createElement('div');
    toast.className = `toast ${type}`;
    toast.textContent = type === 'success' ? `✅ ${message}` : `⚠️ ${message}`;
    document.body.appendChild(toast);

    // Remove after animation
    setTimeout(() => toast.remove(), 3000);
}

// ===================================================================
// SNIPPET MANAGEMENT UI
// ===================================================================

// THE CURRENT SNIPPET
// The editor is either attached to a saved snippet or holds new code:
//   - attached: Save writes the changes back to that snippet (PUT), and
//     "Save as new" makes a copy under a new name;
//   - new code: Save asks for a name and creates a snippet (POST).
// currentSnippet holds the snippet as it was last saved, so comparing it with
// the editor tells us whether there are unsaved changes.
let currentSnippet = null; // {id, name, description, code, shareId?} or null

/** The code that counts as "nothing to lose": the saved code, or the starting example. */
function baselineCode() {
    return currentSnippet ? currentSnippet.code : DEFAULT_CODE;
}

function hasUnsavedChanges() {
    return getEditorCode() !== baselineCode();
}

/** Attach the editor to a saved snippet (or detach it, with null). */
function setCurrentSnippet(snippet) {
    currentSnippet = snippet
        ? { id: snippet.id, name: snippet.name, description: snippet.description || '', code: snippet.code, shareId: snippet.shareId }
        : null;
    elements.snippetSelect.value = currentSnippet ? currentSnippet.id : '';
    updateSaveState();
}

/** Show on the Save buttons whether there's anything to save. */
function updateSaveState() {
    const attached = currentSnippet !== null;
    const dirty = attached && hasUnsavedChanges();

    elements.saveBtn.classList.toggle('dirty', dirty);
    elements.saveBtnLabel.textContent = attached && !dirty ? 'Saved' : 'Save';
    elements.saveBtn.title = attached
        ? (dirty ? `Save changes to "${currentSnippet.name}" (Ctrl+S)` : `"${currentSnippet.name}" has no unsaved changes`)
        : 'Save as a new snippet (Ctrl+S)';
    elements.saveAsBtn.hidden = !attached;
}

// refreshSnippetList is ASYNC because getSnippets() calls the server API.
//
// ASYNC/AWAIT:
// When a function is marked `async`, it always returns a Promise.
// Inside an async function, `await` pauses execution until the Promise resolves.
// This lets us write asynchronous code that READS like synchronous code:
//
//   const snippets = await getSnippets();  ← pauses here until server responds
//   snippets.forEach(...)                  ← runs after data arrives
//
// Without async/await, we'd need nested .then() callbacks ("callback hell").
async function refreshSnippetList() {
    const snippets = await getSnippets();
    const select = elements.snippetSelect;

    // Clear existing options (keep the placeholder)
    select.innerHTML = '<option value="">— Load Snippet —</option>';

    // Add each snippet as an option
    snippets.forEach(s => {
        const option = document.createElement('option');
        option.value = s.id;
        option.textContent = s.name;
        select.appendChild(option);
    });

    // Keep the current snippet selected. If it's no longer listed (deleted, or
    // the user signed out), the editor's code becomes new, unsaved code.
    if (currentSnippet && !snippets.some(s => s.id === currentSnippet.id)) {
        setCurrentSnippet(null);
    } else {
        select.value = currentSnippet ? currentSnippet.id : '';
    }
}

/** Save button and Ctrl+S: update the current snippet, or create one. */
async function handleSave() {
    if (!currentSnippet) {
        await openSaveModal();
        return;
    }
    if (!hasUnsavedChanges()) {
        showToast(`"${currentSnippet.name}" is already saved`, 'success');
        return;
    }
    await saveChanges();
}

/** Write the editor's code back to the current snippet. Returns true on success. */
async function saveChanges() {
    const { id, name, description } = currentSnippet;
    const result = await updateSnippet(id, { name, code: getEditorCode(), description });

    if (result.success) {
        setCurrentSnippet(result.snippet);
        showToast(`Saved "${name}"`, 'success');
        return true;
    }
    if (result.notFound) {
        // Deleted elsewhere, or no longer ours (e.g. signed out in another tab).
        // Keep the code in the editor so nothing is lost.
        setCurrentSnippet(null);
        await refreshSnippetList();
        showToast(`"${name}" doesn't exist any more. Save it as a new snippet.`, 'error');
        return false;
    }
    showToast(result.error, 'error');
    return false;
}

// What to do after the save dialog creates a snippet (e.g. open the share dialog).
let afterSave = null;

// openSaveModal shows the save dialog for a NEW snippet — but if the user isn't
// logged in and auth is available, we first prompt them to sign in.
// If they choose "Save without account", we proceed to the normal save modal.
async function openSaveModal({ suggestedName = '', then = null } = {}) {
    if (authAvailable && !isLoggedIn()) {
        const choice = await showSignInPrompt();
        if (choice === 'cancel') return;
    }

    afterSave = then;
    elements.saveModal.style.display = 'flex';
    elements.snippetName.value = suggestedName;
    elements.snippetName.focus();
    elements.snippetName.select();
}

/** "Save as new": a copy of the editor's code under a new name. */
function saveAsNew() {
    openSaveModal({ suggestedName: currentSnippet ? `${currentSnippet.name} (copy)` : '' });
}

function closeSaveModal() {
    elements.saveModal.style.display = 'none';
    afterSave = null;
}

async function confirmSave() {
    const name = elements.snippetName.value.trim();
    if (!name) {
        showToast('Please enter a snippet name', 'error');
        return;
    }

    const result = await saveSnippet(name, getEditorCode());

    if (result.success) {
        showToast(`Snippet "${name}" saved!`, 'success');
        setCurrentSnippet(result.snippet);
        await refreshSnippetList();
        const then = afterSave;
        closeSaveModal();
        if (then) await then();
    } else {
        showToast(result.error, 'error');
    }
}

async function loadSelectedSnippet() {
    const id = elements.snippetSelect.value;
    const keepSelection = () => { elements.snippetSelect.value = currentSnippet ? currentSnippet.id : ''; };

    if (!id) {
        keepSelection(); // the placeholder isn't a snippet
        return;
    }
    if (hasUnsavedChanges() && !confirm('Discard the unsaved changes in the editor?')) {
        keepSelection();
        return;
    }

    const snippet = await loadSnippet(id);
    if (snippet) {
        setEditorCode(snippet.code);
        setCurrentSnippet(snippet);
        showToast(`Loaded "${snippet.name}"`, 'success');
    } else {
        showToast("That snippet doesn't exist any more", 'error');
        await refreshSnippetList();
    }
}

async function deleteSelectedSnippet() {
    if (!currentSnippet) {
        showToast('Select a snippet to delete', 'error');
        return;
    }

    const { id, name } = currentSnippet;
    if (confirm(`Delete snippet "${name}"?`)) {
        const result = await deleteSnippet(id);
        if (result.success) {
            showToast(`Deleted "${name}"`, 'success');
            // The code stays in the editor as new, unsaved code.
            setCurrentSnippet(null);
            await refreshSnippetList();
        } else {
            showToast(result.error, 'error');
        }
    }
}

// ===================================================================
// SHARE LINKS
// ===================================================================
// Signed-in users can share a saved snippet at /s/{shareId}. Anyone with
// the link can view and run it; nobody else can change it.

const SHARE_ID_PATTERN = /^[0-9A-Za-z]{12}$/;
let sharingSnippetId = null;  // snippet shown in the share modal
let stopSharingArmed = false; // "Stop sharing" needs a second click

async function openShareModal() {
    // Explain what's missing in a dialog, with the next step as a button.
    if (!isLoggedIn()) {
        showSignInToShare();
        return;
    }
    if (!currentSnippet) {
        showShareHelp({
            title: 'Save it first',
            text: 'A share link points to a saved snippet. Save the code in the editor, ' +
                'and the link is created right after.',
            action: { label: 'Save and share', run: () => openSaveModal({ then: openShareModal }) },
        });
        return;
    }

    const snippet = currentSnippet;
    const result = await shareSnippet(snippet.id);
    if (!result.success) {
        // The session may have expired since the page loaded (sign-ins last an hour).
        await checkAuthStatus();
        if (!isLoggedIn()) {
            showSignInToShare();
        } else {
            showToast(result.error, 'error');
        }
        return;
    }

    sharingSnippetId = snippet.id;
    resetStopSharingButton();
    elements.shareSnippetName.textContent = snippet.name;
    elements.shareUrl.value = result.share.url;
    elements.shareOpen.href = result.share.url;
    elements.shareEmbed.value = embedCode(result.share.embedUrl, snippet.name);
    elements.shareUnsavedNote.hidden = !hasUnsavedChanges();
    elements.shareModal.style.display = 'flex';
    elements.shareUrl.focus();
}

function showSignInToShare() {
    showShareHelp({
        title: 'Sign in to share',
        text: 'Share links are for snippets saved to your account, so only you can change ' +
            'them or turn the link off. Sign in with GitHub, then save your snippet and share it. ' +
            'The code in the editor is kept while you sign in.',
        signIn: true,
    });
}

/**
 * The "why can't I share yet" dialog.
 * @param {{title: string, text: string, signIn?: boolean, action?: {label: string, run: Function}}} help
 */
function showShareHelp({ title, text, signIn = false, action = null }) {
    elements.shareHelpTitle.textContent = title;
    elements.shareHelpText.textContent = text;
    elements.shareHelpSignin.hidden = !signIn;
    elements.shareHelpAction.hidden = !action;
    elements.shareHelpAction.textContent = action ? action.label : '';
    elements.shareHelpAction.onclick = action
        ? () => { closeShareHelp(); action.run(); }
        : null;
    elements.shareHelpModal.style.display = 'flex';
    (action ? elements.shareHelpAction : signIn ? elements.shareHelpSignin : elements.shareHelpDismiss).focus();
}

function closeShareHelp() {
    elements.shareHelpModal.style.display = 'none';
}

/** "Save changes" inside the share dialog: the link then shows the editor's code. */
async function saveChangesFromShareDialog() {
    if (currentSnippet && await saveChanges()) {
        elements.shareUnsavedNote.hidden = true;
    }
}

// ===================================================================
// KEEPING THE EDITOR'S CODE ACROSS SIGN-IN
// ===================================================================
// Signing in leaves the page (GitHub, then back to /). Without this, the code
// in the editor would be replaced by the starting example on return.

const DRAFT_KEY = 'pyplayground_draft';

/** Remember the editor's code if it has unsaved work. Called before sign-in. */
function stashDraft() {
    if (!hasUnsavedChanges()) return;
    try {
        sessionStorage.setItem(DRAFT_KEY, getEditorCode());
    } catch (err) {
        // Storage unavailable: the draft is lost, as before
    }
}

/** Put a remembered draft back in the editor (once). */
function restoreDraft() {
    let draft = null;
    try {
        draft = sessionStorage.getItem(DRAFT_KEY);
        sessionStorage.removeItem(DRAFT_KEY);
    } catch (err) {
        return;
    }
    if (draft) {
        setEditorCode(draft);
        updateSaveState();
        showToast('Your code from before signing in is back in the editor', 'success');
    }
}

/** The <iframe> tag for putting a shared snippet on another website. */
function embedCode(embedUrl, name) {
    const attr = (value) => String(value)
        .replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
    return `<iframe src="${attr(embedUrl)}" title="${attr(name)} — PyPlayground" ` +
        'width="100%" height="420" style="border:1px solid #30363d;border-radius:8px" ' +
        'loading="lazy" allow="clipboard-write"></iframe>';
}

function closeShareModal() {
    elements.shareModal.style.display = 'none';
    sharingSnippetId = null;
    resetStopSharingButton();
}

function resetStopSharingButton() {
    stopSharingArmed = false;
    elements.shareStop.textContent = 'Stop sharing';
}

async function stopSharing() {
    if (!sharingSnippetId) return;
    if (!stopSharingArmed) {
        // Ask for a second click: the old link can't be brought back.
        stopSharingArmed = true;
        elements.shareStop.textContent = 'Click again: the link will stop working';
        return;
    }
    const result = await unshareSnippet(sharingSnippetId);
    if (result.success) {
        showToast('Sharing turned off. The old link no longer works.', 'success');
        closeShareModal();
    } else {
        showToast(result.error, 'error');
        resetStopSharingButton();
    }
}

async function copyText(text, message) {
    try {
        await navigator.clipboard.writeText(text);
        showToast(message, 'success');
    } catch (err) {
        showToast('Couldn\'t copy. Select the text and copy it instead.', 'error');
    }
}

/**
 * "Open in playground" on a shared page links to /?fork={shareId}.
 * Put that code in the editor as a new, unsaved snippet.
 */
async function openForkFromURL() {
    const params = new URLSearchParams(window.location.search);
    const shareId = params.get('fork');
    if (shareId === null) return;

    // Tidy the address bar so a reload doesn't replace the user's edits.
    params.delete('fork');
    const query = params.toString();
    history.replaceState(null, '', window.location.pathname + (query ? `?${query}` : '') + window.location.hash);

    const shared = SHARE_ID_PATTERN.test(shareId) ? await getSharedSnippet(shareId) : null;
    if (!shared) {
        showToast('That shared snippet isn\'t available any more', 'error');
        return;
    }
    setCurrentSnippet(null);
    setEditorCode(shared.code);
    updateSaveState();
    showToast(`Opened a copy of "${shared.name}". Save it to keep it.`, 'success');
}

// ===================================================================
// RUN TARGET (Browser vs Server)
// ===================================================================

const RUN_TARGET_KEY = 'pyplayground_run_target';

/**
 * Show the Browser/Server toggle if the server can run code, and restore
 * the user's last choice. Without server support, code always runs in the browser.
 */
async function initRunTarget() {
    const config = await getServerConfig();
    if (!config.serverExecution) return;

    elements.runTarget.hidden = false;
    elements.runTargetBtns.forEach(btn => {
        btn.addEventListener('click', () => setRunTarget(btn.dataset.target));
    });

    let saved = null;
    try {
        saved = localStorage.getItem(RUN_TARGET_KEY);
    } catch (err) {
        // Storage can be unavailable (e.g. private browsing) — just use the default
    }
    if (saved === 'server') setRunTarget('server');
}

function setRunTarget(target) {
    if (isRunning) return;
    runTarget = target;

    elements.runTargetBtns.forEach(btn => {
        const active = btn.dataset.target === target;
        btn.classList.toggle('active', active);
        btn.setAttribute('aria-checked', String(active));
    });

    // The server is always ready; the browser runtime may still be loading
    if (target === 'server' || isPyodideReady) {
        setStatus('ready', 'Ready');
    } else {
        setStatus('loading', 'Loading Python...');
    }

    try {
        localStorage.setItem(RUN_TARGET_KEY, target);
    } catch (err) {
        // Not being able to remember the choice is fine
    }
}

// ===================================================================
// RESIZE HANDLE
// ===================================================================

function setupResize() {
    const handle = document.getElementById('resize-handle');
    const container = document.querySelector('.playground-container');
    const editorPanel = document.querySelector('.editor-panel');
    let isResizing = false;

    handle.addEventListener('mousedown', (e) => {
        isResizing = true;
        document.body.style.cursor = 'col-resize';
        document.body.style.userSelect = 'none';
        e.preventDefault();
    });

    document.addEventListener('mousemove', (e) => {
        if (!isResizing) return;

        const containerRect = container.getBoundingClientRect();
        const percentage = ((e.clientX - containerRect.left) / containerRect.width) * 100;

        // Clamp between 25% and 75%
        const clamped = Math.max(25, Math.min(75, percentage));

        editorPanel.style.flex = 'none';
        editorPanel.style.width = `${clamped}%`;
    });

    document.addEventListener('mouseup', () => {
        if (isResizing) {
            isResizing = false;
            document.body.style.cursor = '';
            document.body.style.userSelect = '';
        }
    });
}

// ===================================================================
// EVENT LISTENERS
// ===================================================================

function setupEventListeners() {
    // Run button
    elements.runBtn.addEventListener('click', runCode);

    // Clear output
    elements.clearBtn.addEventListener('click', () => {
        clearOutput();
        appendOutput('Output cleared.\n', 'info');
    });

    // Save snippet
    elements.saveBtn.addEventListener('click', handleSave);
    elements.saveAsBtn.addEventListener('click', saveAsNew);
    elements.saveConfirm.addEventListener('click', confirmSave);
    elements.saveCancel.addEventListener('click', closeSaveModal);
    elements.saveModalClose.addEventListener('click', closeSaveModal);

    // Save modal — enter key to confirm
    elements.snippetName.addEventListener('keydown', (e) => {
        if (e.key === 'Enter') confirmSave();
        if (e.key === 'Escape') closeSaveModal();
    });

    // Load snippet
    elements.snippetSelect.addEventListener('change', loadSelectedSnippet);

    // Delete snippet
    elements.deleteBtn.addEventListener('click', deleteSelectedSnippet);

    // Share links
    elements.shareBtn.addEventListener('click', openShareModal);
    elements.shareModalClose.addEventListener('click', closeShareModal);
    elements.shareModal.addEventListener('click', (e) => {
        if (e.target === elements.shareModal) closeShareModal();
    });
    elements.shareCopyUrl.addEventListener('click', () => copyText(elements.shareUrl.value, 'Link copied'));
    elements.shareUrl.addEventListener('focus', () => elements.shareUrl.select());
    elements.shareCopyEmbed.addEventListener('click', () => copyText(elements.shareEmbed.value, 'Embed code copied'));
    elements.shareEmbed.addEventListener('focus', () => elements.shareEmbed.select());
    elements.shareStop.addEventListener('click', stopSharing);
    elements.shareSaveChanges.addEventListener('click', saveChangesFromShareDialog);
    elements.shareHelpClose.addEventListener('click', closeShareHelp);
    elements.shareHelpDismiss.addEventListener('click', closeShareHelp);
    elements.shareHelpModal.addEventListener('click', (e) => {
        if (e.target === elements.shareHelpModal) closeShareHelp();
    });

    // Save-state indicator follows every edit.
    const editor = getEditorInstance();
    if (editor) editor.onDidChangeModelContent(updateSaveState);

    // Any "Sign in" link leaves the page: keep the editor's code for the return.
    let leavingToSignIn = false;
    document.addEventListener('click', (e) => {
        if (e.target.closest('a[href="/auth/github/login"]')) {
            stashDraft();
            leavingToSignIn = true; // the code is kept, so no "leave page?" warning
        }
    }, true);

    // The sign-in ended and couldn't be refreshed (see apiFetch in auth.js).
    // The editor keeps its code; the list now shows what a signed-out visitor sees.
    window.addEventListener('pyplayground:session-ended', async () => {
        showToast('Your sign-in has expired. Sign in again to save to your account.', 'error');
        await refreshSnippetList();
    });

    // Warn before leaving with unsaved changes to a saved snippet.
    window.addEventListener('beforeunload', (e) => {
        if (!leavingToSignIn && currentSnippet && hasUnsavedChanges()) e.preventDefault();
    });

    // Theme toggle
    initThemeToggle();

    // Keyboard shortcuts modal
    elements.shortcutsBtn.addEventListener('click', () => {
        elements.shortcutsModal.style.display = 'flex';
    });
    elements.shortcutsClose.addEventListener('click', () => {
        elements.shortcutsModal.style.display = 'none';
    });

    // Close modals on overlay click
    elements.shortcutsModal.addEventListener('click', (e) => {
        if (e.target === elements.shortcutsModal) elements.shortcutsModal.style.display = 'none';
    });
    elements.saveModal.addEventListener('click', (e) => {
        if (e.target === elements.saveModal) closeSaveModal();
    });

    // Global keyboard shortcuts
    document.addEventListener('keydown', (e) => {
        // Ctrl+Enter — Run code
        if (e.ctrlKey && e.key === 'Enter') {
            e.preventDefault();
            runCode();
        }

        // Ctrl+S — Save snippet
        if ((e.ctrlKey || e.metaKey) && e.key === 's') {
            e.preventDefault();
            handleSave();
        }

        // Ctrl+L — Clear output
        if (e.ctrlKey && e.key === 'l') {
            e.preventDefault();
            clearOutput();
            appendOutput('Output cleared.\n', 'info');
        }

        // Escape — Close modals
        if (e.key === 'Escape') {
            elements.shortcutsModal.style.display = 'none';
            closeSaveModal();
            closeShareModal();
            closeShareHelp();
        }
    });

    // Resize handle
    setupResize();
}
