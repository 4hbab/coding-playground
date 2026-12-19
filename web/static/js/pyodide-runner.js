// ===================================================================
// pyodide-runner.js — Run Python in the browser (used by shared pages)
// ===================================================================
// A small wrapper around pyodide-worker.js for pages that only need to
// run one piece of code at a time: the shared-snippet page and embeds.
//
// Pyodide is about 10 MB, so nothing is downloaded until the first run.
// If code runs past the time limit, the worker is stopped (that's the only
// way to interrupt Python running in a worker) and a fresh one is started
// on the next run.
//
// Usage:
//   const runner = new PyodideRunner({
//       onOutput: (text, kind) => ...,   // kind: 'stdout' | 'stderr' | 'error'
//       onStatus: (message) => ...,      // loading progress
//   });
//   await runner.run('print(1)');        // resolves when the run is over
// ===================================================================

class PyodideRunner {
    constructor({ onOutput, onStatus = () => {}, timeoutMs = 10000, workerPath = '/static/js/pyodide-worker.js' }) {
        this.onOutput = onOutput;
        this.onStatus = onStatus;
        this.timeoutMs = timeoutMs;
        this.workerPath = workerPath;
        this.worker = null;
        this.ready = null;   // Promise that resolves when Python has loaded
        this.finish = null;  // resolves the current run(), or null when idle
        this.timer = null;
        this.busy = false;
    }

    /** True from the moment run() is called (including loading) until the run ends. */
    get isRunning() {
        return this.busy;
    }

    /** Start loading Python (if not already). Resolves when it's ready to run code. */
    load() {
        if (this.ready) return this.ready;

        const ready = new Promise((resolve, reject) => {
            const worker = new Worker(this.workerPath);
            this.worker = worker;

            worker.onmessage = (event) => {
                const { type, text, error, message } = event.data;
                switch (type) {
                    case 'ready':
                        resolve();
                        break;
                    case 'status':
                        this.onStatus(message);
                        break;
                    case 'started':
                        this._startTimer();
                        break;
                    case 'stdout':
                    case 'result':
                        this.onOutput(text + '\n', 'stdout');
                        break;
                    case 'stderr':
                        this.onOutput(text + '\n', 'stderr');
                        break;
                    case 'error':
                        if (this.finish) {
                            this.onOutput('❌ ' + error + '\n', 'error'); // the code raised
                        } else {
                            reject(new Error(error)); // Python failed to load
                        }
                        break;
                    case 'completed':
                        this._done();
                        break;
                }
            };

            worker.onerror = (event) => {
                const msg = event.message || 'The Python worker stopped unexpectedly';
                reject(new Error(msg));
                if (this.finish) {
                    this.onOutput('❌ ' + msg + '\n', 'error');
                    this._reset();
                    this._done();
                }
            };

            worker.postMessage({ type: 'init' });
        });

        this.ready = ready;
        // After a failed load, the next call starts over.
        ready.catch(() => {
            if (this.ready === ready) this._reset();
        });
        return ready;
    }

    /** Run code. Loads Python first if needed. Rejects only if Python can't load. */
    async run(code) {
        if (this.busy) return;
        this.busy = true;
        try {
            await this.load();
        } catch (err) {
            this.busy = false;
            throw err;
        }
        return new Promise((resolve) => {
            this.finish = () => {
                this.busy = false;
                resolve();
            };
            this.worker.postMessage({ type: 'run', code });
        });
    }

    _startTimer() {
        clearTimeout(this.timer);
        this.timer = setTimeout(() => {
            this.onOutput(
                `\n⏱️ Stopped after ${this.timeoutMs / 1000} seconds. ` +
                'The code may contain an infinite loop or a very long computation.\n',
                'error'
            );
            this._reset();
            this._done();
        }, this.timeoutMs);
    }

    _done() {
        clearTimeout(this.timer);
        const finish = this.finish;
        this.finish = null;
        if (finish) finish();
    }

    _reset() {
        if (this.worker) this.worker.terminate();
        this.worker = null;
        this.ready = null;
    }
}
