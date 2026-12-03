import { afterEach, describe, expect, it, vi } from 'vitest';
import { uploadQueue } from '#lib/upload/index.ts';
import { sendFiles } from './actions.ts';
import { explorer } from './explorer.svelte.ts';

afterEach(() => {
	vi.restoreAllMocks();
});

describe('sendFiles with nothing to send', () => {
	it('neither lists the target folder nor queues anything', async () => {
		const listRoot = vi
			.spyOn(explorer.api, 'listRoot')
			.mockResolvedValue({ children: [] } as never);
		const listFolder = vi
			.spyOn(explorer.api, 'listFolder')
			.mockResolvedValue({ children: [] } as never);
		const enqueue = vi.spyOn(uploadQueue, 'enqueue').mockReturnValue([]);
		await sendFiles([], { spaceId: 7, parentId: null }, []);
		await sendFiles([], { spaceId: 7, parentId: 'folder-1' }, []);
		expect(listRoot).not.toHaveBeenCalled();
		expect(listFolder).not.toHaveBeenCalled();
		expect(enqueue).not.toHaveBeenCalled();
	});
});
