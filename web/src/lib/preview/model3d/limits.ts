import { stlBinaryTriangles, type ModelFormat } from './format.ts';
import { DEFAULT_MESH_LIMITS, type MeshLimits } from './mesh.ts';

export { modelFormat } from './format.ts';

/*
 * Pure decisions of the 3D viewer: which format a file is, and how big a
 * model this device is asked to show. A phone, or a machine with little
 * memory, gets lower limits; past them the download is offered and nothing
 * is fetched.
 */

export interface ViewLimits {
	/** The biggest file fetched to show. */
	maxBytes: number;
	/** The most triangles sent to the graphics card. */
	maxTriangles: number;
}

const MIB = 2 ** 20;
export const DESKTOP_LIMITS: ViewLimits = { maxBytes: 200 * MIB, maxTriangles: 3_000_000 };
export const SMALL_LIMITS: ViewLimits = { maxBytes: 64 * MIB, maxTriangles: 1_000_000 };

/**
 * The limits of a device: lower with a coarse pointer (a phone, a tablet) or
 * 4 GB of memory or less (`navigator.deviceMemory`, when the browser tells).
 */
export function viewLimits(device: { coarse: boolean; deviceMemory?: number }): ViewLimits {
	const small =
		device.coarse || (device.deviceMemory !== undefined && device.deviceMemory <= 4);
	return small ? SMALL_LIMITS : DESKTOP_LIMITS;
}

/** The limits of the device the page runs on. */
export function deviceViewLimits(): ViewLimits {
	const coarse =
		typeof matchMedia === 'function' && matchMedia('(pointer: coarse)').matches;
	const memory = (globalThis.navigator as { deviceMemory?: number } | undefined)?.deviceMemory;
	return viewLimits({ coarse, deviceMemory: typeof memory === 'number' ? memory : undefined });
}

/** The limits of a read on this device: the server's, with the device's triangles. */
export function meshLimitsFor(view: ViewLimits): MeshLimits {
	return { ...DEFAULT_MESH_LIMITS, maxTriangles: view.maxTriangles };
}

/**
 * Whether a model is too big to show here, before anything is fetched: by its
 * size, and for a binary STL by the triangles its size gives. Other formats
 * are stopped by the worker or `checkGltf`, before the graphics card.
 */
export function tooLargeToView(
	format: ModelFormat,
	size: number,
	limits: ViewLimits
): boolean {
	if (size > limits.maxBytes) return true;
	if (format === 'stl') {
		const triangles = stlBinaryTriangles(size);
		if (triangles !== null && triangles > limits.maxTriangles) return true;
	}
	return false;
}
