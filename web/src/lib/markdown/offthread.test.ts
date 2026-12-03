import { afterEach, describe, expect, it, vi } from 'vitest';
import { markdownHtml } from './html.ts';
import {
	MAX_HTML_LENGTH,
	MAX_TAGS,
	MarkdownTooHeavyError,
	RENDER_TIMEOUT_MS,
	markdownHtmlOffThread,
	type MarkdownWorker
} from './offthread.ts';

/** Stands in for the worker: answers with `answer(source)`, or never when it is undefined. */
class FakeWorker implements MarkdownWorker {
	onmessage: ((event: MessageEvent) => void) | null = null;
	onerror: ((event: ErrorEvent) => void) | null = null;
	terminated = 0;
	received: string[] = [];
	constructor(private answer?: (source: string) => unknown) {}
	postMessage(source: string) {
		this.received.push(source);
		const answer = this.answer;
		if (answer)
			queueMicrotask(() =>
				this.onmessage?.(new MessageEvent('message', { data: answer(source) }))
			);
	}
	terminate() {
		this.terminated++;
	}
}

function start(worker: FakeWorker, extra: { signal?: AbortSignal } = {}) {
	const createWorker = vi.fn(() => worker);
	return { createWorker, result: markdownHtmlOffThread('# Title', { createWorker, ...extra }) };
}

afterEach(() => {
	vi.useRealTimers();
});

describe('markdownHtmlOffThread', () => {
	it('answers the HTML of the worker, and stops it', async () => {
		const worker = new FakeWorker(markdownHtml);
		const { result } = start(worker);
		await expect(result).resolves.toBe('<h1>Title</h1>');
		expect(worker.received).toEqual(['# Title']);
		expect(worker.terminated).toBe(1);
	});

	it('stops a worker that takes longer than the time limit', async () => {
		vi.useFakeTimers();
		const worker = new FakeWorker(); // a parser stuck on a hostile file
		const { result } = start(worker);
		const settled = vi.fn();
		result.then(settled, settled);
		await vi.advanceTimersByTimeAsync(RENDER_TIMEOUT_MS - 1);
		expect(settled).not.toHaveBeenCalled();
		await vi.advanceTimersByTimeAsync(1);
		await expect(result).rejects.toBeInstanceOf(MarkdownTooHeavyError);
		expect(worker.terminated).toBe(1);
	});

	it('refuses HTML longer than the size limit: a table padded to 1,000 columns', async () => {
		// 6 KiB of Markdown: every one-word line becomes a row of 1,000 cells.
		const table = `|${'a|'.repeat(1000)}\n|${'-|'.repeat(1000)}\n${'a\n'.repeat(1000)}`;
		expect(table.length).toBeLessThan(8 * 1024);
		const worker = new FakeWorker(markdownHtml);
		const createWorker = () => worker;
		const result = markdownHtmlOffThread(table, { createWorker });
		await expect(result).rejects.toBeInstanceOf(MarkdownTooHeavyError);
		expect(worker.terminated).toBe(1);
	});

	it('refuses HTML with more tags than the limit, however short', async () => {
		// 100,000 empty cells: 1.1 MiB of HTML, under the size limit, too long to lay out.
		const table = `|${'a|'.repeat(100)}\n|${'-|'.repeat(100)}\n${'a\n'.repeat(1000)}`;
		const html = markdownHtml(table);
		expect(html.length).toBeLessThan(MAX_HTML_LENGTH);
		const worker = new FakeWorker(() => html);
		const { result } = start(worker);
		await expect(result).rejects.toBeInstanceOf(MarkdownTooHeavyError);
	});

	it('keeps HTML of exactly the tag limit', async () => {
		const worker = new FakeWorker(() => '<br>'.repeat(MAX_TAGS));
		const { result } = start(worker);
		await expect(result).resolves.toHaveLength(4 * MAX_TAGS);
	});

	it('refuses HTML one character over the size limit, even with few tags', async () => {
		// Only the length is over: the tag limit cannot be what refuses it.
		const worker = new FakeWorker(() => 'x'.repeat(MAX_HTML_LENGTH + 1));
		const { result } = start(worker);
		await expect(result).rejects.toBeInstanceOf(MarkdownTooHeavyError);
		expect(worker.terminated).toBe(1);
	});

	it('keeps HTML of exactly the size limit', async () => {
		const worker = new FakeWorker(() => 'x'.repeat(MAX_HTML_LENGTH));
		const { result } = start(worker);
		await expect(result).resolves.toHaveLength(MAX_HTML_LENGTH);
	});

	it('fails, and stops the worker, when the worker fails', async () => {
		const worker = new FakeWorker();
		const { result } = start(worker);
		worker.onerror?.(new Event('error') as ErrorEvent);
		await expect(result).rejects.toThrow('markdown worker failed');
		expect(worker.terminated).toBe(1);
	});

	it('refuses an answer that is not text', async () => {
		const worker = new FakeWorker(() => ({ html: '<p>x</p>' }));
		const { result } = start(worker);
		await expect(result).rejects.toThrow('unexpected answer');
	});

	it('stops the worker when the viewer moves on', async () => {
		const controller = new AbortController();
		const worker = new FakeWorker();
		const { result } = start(worker, { signal: controller.signal });
		controller.abort(new Error('closed'));
		await expect(result).rejects.toThrow('closed');
		expect(worker.terminated).toBe(1);
	});

	it('starts no worker for a request already aborted', async () => {
		const controller = new AbortController();
		controller.abort(new Error('closed'));
		const worker = new FakeWorker(markdownHtml);
		const { createWorker, result } = start(worker, { signal: controller.signal });
		await expect(result).rejects.toThrow('closed');
		expect(createWorker).not.toHaveBeenCalled();
	});
});
