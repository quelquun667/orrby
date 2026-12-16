import { MeshError, type MeshErrorCode, type MeshLimits, type WorkerFormat } from './mesh.ts';
import type { MaterialRange } from './mtl.ts';
import { readOBJ } from './obj.ts';
import { readSTL } from './stl.ts';
import { read3MF } from './threemf.ts';

/** What the page sends the worker. */
export interface WorkerRequest {
	format: WorkerFormat;
	bytes: ArrayBuffer;
	limits: MeshLimits;
}

/** What the worker answers: the mesh, or why there is none. */
export type WorkerResponse =
	| {
			positions: Float32Array;
			indices: Uint32Array;
			dropped: number;
			mtllib?: string | null;
			materials?: MaterialRange[];
	  }
	| { error: MeshErrorCode };

/** The worker's work, callable without a worker (tests). */
export function readMesh({ format, bytes, limits }: WorkerRequest): WorkerResponse {
	try {
		const data = new Uint8Array(bytes);
		const mesh =
			format === 'stl'
				? readSTL(data, limits)
				: format === 'obj'
					? readOBJ(data, limits)
					: read3MF(data, limits);
		return {
			positions: mesh.positions,
			indices: mesh.indices,
			dropped: mesh.dropped,
			mtllib: mesh.mtllib,
			materials: mesh.materials
		};
	} catch (error) {
		if (error instanceof MeshError) return { error: error.code };
		// RangeError (an allocation the engine refused) and the rest: the file is not shown.
		return { error: error instanceof RangeError ? 'too_large' : 'corrupt' };
	}
}
