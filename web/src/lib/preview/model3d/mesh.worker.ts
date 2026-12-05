/// <reference lib="webworker" />
import { readMesh, type WorkerRequest, type WorkerResponse } from './read.ts';

/*
 * Reads an STL, OBJ or 3MF off the page's thread. The arrays of the mesh are
 * transferred back, not copied.
 */
self.onmessage = (event: MessageEvent<WorkerRequest>) => {
	const answer: WorkerResponse = readMesh(event.data);
	if ('error' in answer) {
		self.postMessage(answer);
		return;
	}
	self.postMessage(answer, [answer.positions.buffer, answer.indices.buffer]);
};
