import { describe, expect, it, vi } from 'vitest';
import { ConvertError, createConvertApi } from './client.ts';

function answer(status: number, body: unknown): typeof fetch {
	return vi.fn(async () => new Response(JSON.stringify(body), { status })) as never;
}

describe('the Convert client', () => {
	it('asks the offers of a file at its own address', async () => {
		const fetchFn = answer(200, {
			available: true,
			actions: [
				{ id: 'image.webp', family: 'image', ext: '.webp', resize: true, needsSize: false }
			]
		});
		const offers = await createConvertApi(fetchFn).offers('a/b');
		expect(offers.map((o) => o.id)).toEqual(['image.webp']);
		expect(vi.mocked(fetchFn).mock.calls[0][0]).toBe('/api/v1/addons/convert/actions/a%2Fb');
	});

	it('shows nothing when the Tools service is missing', async () => {
		const fetchFn = answer(200, {
			available: false,
			actions: [
				{ id: 'image.webp', family: 'image', ext: '.webp', resize: true, needsSize: false }
			]
		});
		expect(await createConvertApi(fetchFn).offers('x')).toEqual([]);
	});

	it('posts the files, the action and the size', async () => {
		const fetchFn = answer(202, { tasks: [{ node: 'x', task: 7 }] });
		const tasks = await createConvertApi(fetchFn).convert({
			nodes: ['x'],
			action: 'image.webp',
			maxSide: 1600
		});
		expect(tasks).toEqual([{ node: 'x', task: 7 }]);
		const [url, init] = vi.mocked(fetchFn).mock.calls[0];
		expect(url).toBe('/api/v1/addons/convert/convert');
		expect(init?.method).toBe('POST');
		expect(JSON.parse(String(init?.body))).toEqual({
			nodes: ['x'],
			action: 'image.webp',
			maxSide: 1600
		});
	});

	it('keeps the code, the status and the file of a refusal', async () => {
		const fetchFn = answer(413, { error: { code: 'too_large', message: 'big', node: 'n1' } });
		const error = await createConvertApi(fetchFn)
			.convert({ nodes: ['n1'], action: 'video.mp4' })
			.catch((e: unknown) => e);
		expect(error).toBeInstanceOf(ConvertError);
		expect(error).toMatchObject({ status: 413, code: 'too_large', node: 'n1' });
	});

	it('turns an answer that is not the documented JSON into `unknown`, and a lost network into `network`', async () => {
		const html = vi.fn(async () => new Response('<html>', { status: 502 })) as never;
		await expect(createConvertApi(html).offers('x')).rejects.toMatchObject({
			code: 'unknown',
			status: 502
		});
		const lost = vi.fn(async () => {
			throw new TypeError('failed');
		}) as never;
		await expect(createConvertApi(lost).offers('x')).rejects.toMatchObject({ code: 'network' });
	});
});
