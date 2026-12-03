import { describe, expect, it } from 'vitest';
import type { EngineEvents, EngineHandle, EngineJob, UploadEngine } from './engine.ts';
import { UploadQueueState } from './queue.svelte.ts';

const flush = () => new Promise((resolve) => setTimeout(resolve, 0));

/** An engine that finishes every upload at once with a node id. */
function instantEngine(nodeId: string | null): UploadEngine {
	return {
		create(_job: EngineJob, events: EngineEvents): EngineHandle {
			return {
				start: () => queueMicrotask(() => events.onDone(nodeId)),
				pause: () => {},
				cancel: async () => {}
			};
		}
	};
}

function queueWith(nodeId: string | null, readName?: (id: string) => Promise<string>) {
	return new UploadQueueState({
		engine: instantEngine(nodeId),
		createFolder: async () => ({ id: 'folder' }),
		readName
	});
}

const file = (name: string) => ({ file: new File(['x'], name), relativePath: name });
const target = { spaceId: 1, parentId: null };

describe('enqueue', () => {
	it('returns the ids of the tasks it made, in the order of the items', () => {
		const queue = queueWith(null);
		const ids = queue.enqueue([file('a.bin'), file('b.bin')], target);
		expect(ids).toEqual(queue.tasks.map((task) => task.id));
		expect(queue.enqueue([], target)).toEqual([]);
	});
});

describe('the name the server gave', () => {
	it('is read from the node id once the file is done', async () => {
		const queue = queueWith('node-1', async () => 'gros-2go (3).bin');
		queue.enqueue([file('gros-2go.bin')], target);
		await flush();
		expect(queue.tasks[0].status).toBe('done');
		expect(queue.tasks[0].name).toBe('gros-2go.bin');
		expect(queue.tasks[0].finalName).toBe('gros-2go (3).bin');
	});

	it('stays unset when the server sends no id or the name cannot be read', async () => {
		const noId = queueWith(null, async () => 'never');
		noId.enqueue([file('a.bin')], target);
		const unreadable = queueWith('node-2', async () => {
			throw new Error('offline');
		});
		unreadable.enqueue([file('b.bin')], target);
		await flush();
		expect(noId.tasks[0].finalName).toBeUndefined();
		expect(unreadable.tasks[0].status).toBe('done');
		expect(unreadable.tasks[0].finalName).toBeUndefined();
	});
});
