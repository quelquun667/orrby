/**
 * Markdown to HTML in a worker, with a time limit and a size limit.
 *
 * micromark is not linear on every input: on this machine, 20 KiB of nested
 * list markers ("- - - - … a") take 29 s, 20 KiB of "_a**" take 4 s, and a
 * table of 1,000 columns followed by 4,000 one-word lines (12 KiB) becomes
 * 39 MiB of HTML, every short row being padded to the width of the header.
 * The reader reads up to 1 MiB, and a Markdown file can be shared: on the
 * page, such a file would freeze the tab of everyone who opens it. In a
 * worker, the page stays responsive, and the worker is stopped when it takes
 * longer than `timeoutMs`. Its HTML is then parsed and laid out on the page,
 * which has a cost of its own: in Chromium, 7.2 Mi characters of table
 * (838,000 cells) took 0.7 s to parse and 5.3 s to lay out. So the answer is
 * also refused past `maxLength` characters or `maxTags` tags.
 */

/** Generous: a 1 MiB README takes about 1.5 s here, a slow phone several times that. */
export const RENDER_TIMEOUT_MS = 10_000;

/** 4 Mi characters: an ordinary file writes about 1.1 times its size in HTML. */
export const MAX_HTML_LENGTH = 4 * 1024 * 1024;

/**
 * 200,000 tags, about 100,000 elements: a long README has a few tens of
 * thousands. micromark writes every `<` of the text as `&lt;`, so each `<` of
 * its HTML opens a tag.
 */
export const MAX_TAGS = 200_000;

/** True when `html` has more than `max` tags. */
function tooManyTags(html: string, max: number): boolean {
	let count = 0;
	for (let at = html.indexOf('<'); at !== -1; at = html.indexOf('<', at + 1)) {
		if (++count > max) return true;
	}
	return false;
}

/** The file is too long or too complex to render: show its source instead. */
export class MarkdownTooHeavyError extends Error {
	constructor(reason: 'time' | 'size') {
		super(`markdown too heavy to render (${reason})`);
		this.name = 'MarkdownTooHeavyError';
	}
}

/** What `markdownHtmlOffThread` needs of a Worker, so that a test can stand in for one. */
export interface MarkdownWorker {
	onmessage: ((event: MessageEvent) => void) | null;
	onerror: ((event: ErrorEvent) => void) | null;
	postMessage(source: string): void;
	terminate(): void;
}

export interface OffThreadOptions {
	createWorker: () => MarkdownWorker;
	signal?: AbortSignal;
	timeoutMs?: number;
	maxLength?: number;
	maxTags?: number;
}

/**
 * The HTML of `source`, written by a fresh worker that is always stopped
 * afterwards. Rejects with `MarkdownTooHeavyError` past the time or size
 * limit, with the abort reason when `signal` aborts, and with an Error when
 * the worker fails (out of memory, for instance).
 */
export function markdownHtmlOffThread(source: string, options: OffThreadOptions): Promise<string> {
	const timeoutMs = options.timeoutMs ?? RENDER_TIMEOUT_MS;
	const maxLength = options.maxLength ?? MAX_HTML_LENGTH;
	const maxTags = options.maxTags ?? MAX_TAGS;
	const { signal } = options;
	return new Promise<string>((resolve, reject) => {
		if (signal?.aborted) {
			reject(signal.reason);
			return;
		}
		const worker = options.createWorker();
		const onAbort = () => finish(() => reject(signal?.reason));
		function finish(settle: () => void) {
			clearTimeout(timer);
			signal?.removeEventListener('abort', onAbort);
			worker.onmessage = null;
			worker.onerror = null;
			worker.terminate();
			settle();
		}
		worker.onmessage = (event) => {
			const html: unknown = event.data;
			finish(() => {
				if (typeof html !== 'string')
					reject(new Error('markdown worker: unexpected answer'));
				else if (html.length > maxLength || tooManyTags(html, maxTags))
					reject(new MarkdownTooHeavyError('size'));
				else resolve(html);
			});
		};
		worker.onerror = () => finish(() => reject(new Error('markdown worker failed')));
		signal?.addEventListener('abort', onAbort, { once: true });
		const timer = setTimeout(
			() => finish(() => reject(new MarkdownTooHeavyError('time'))),
			timeoutMs
		);
		worker.postMessage(source);
	});
}

/** The worker of `worker.ts`, bundled by Vite as a script of the app (`script-src 'self'`). */
export function startMarkdownWorker(): MarkdownWorker {
	return new Worker(new URL('./worker.ts', import.meta.url), {
		type: 'module',
		name: 'markdown'
	});
}
