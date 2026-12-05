import type { ModelFormat } from './mesh.ts';

/*
 * The framing of the 3D viewer, pure: the box of a mesh, where the camera
 * starts (isometric, from (1, 1, 1), the box fitted with the thumbnail's
 * margin), and the size line.
 */

export type Vec3 = [number, number, number];
export interface Box {
	min: Vec3;
	max: Vec3;
}

/** The thumbnail's margin: 8 % of the picture on each side. */
export const MARGIN = 0.08;

/** The box of the vertices the triangles use; null when there is none. */
export function meshBounds(positions: Float32Array, indices: Uint32Array): Box | null {
	if (indices.length === 0) return null;
	const min: Vec3 = [Infinity, Infinity, Infinity];
	const max: Vec3 = [-Infinity, -Infinity, -Infinity];
	for (let i = 0; i < indices.length; i++) {
		const at = indices[i] * 3;
		for (let k = 0; k < 3; k++) {
			const v = positions[at + k];
			if (v < min[k]) min[k] = v;
			if (v > max[k]) max[k] = v;
		}
	}
	return finiteBox({ min, max }) ? { min, max } : null;
}

function finiteBox(box: Box): boolean {
	return [...box.min, ...box.max].every(Number.isFinite);
}

export interface CameraStart {
	target: Vec3;
	position: Vec3;
	near: number;
	far: number;
}

/**
 * Where a perspective camera of vertical field `fovDegrees` and aspect
 * `aspect` (width / height) starts: looking at the centre of the box from the
 * direction (1, 1, 1), far enough that the sphere around the box fits the
 * narrower side less the margin. A flat box or a point is framed as a box of
 * size 1, with no division by zero. Null for a box that is not finite.
 */
export function fitView(
	box: Box,
	fovDegrees: number,
	aspect: number,
	margin: number = MARGIN
): CameraStart | null {
	if (!finiteBox(box)) return null;
	const target: Vec3 = [0, 1, 2].map((k) => (box.min[k] + box.max[k]) / 2) as Vec3;
	const size = [0, 1, 2].map((k) => box.max[k] - box.min[k]);
	let radius = Math.hypot(size[0], size[1], size[2]) / 2;
	if (!(radius > 0) || !Number.isFinite(radius)) radius = 0.5;
	const half = (fovDegrees * Math.PI) / 360;
	const vertical = Math.tan(half);
	const horizontal = vertical * (aspect > 0 && Number.isFinite(aspect) ? aspect : 1);
	const narrow = Math.atan(Math.min(vertical, horizontal));
	const distance = radius / Math.sin(narrow) / (1 - 2 * margin);
	const step = distance / Math.sqrt(3);
	return {
		target,
		position: [target[0] + step, target[1] + step, target[2] + step],
		near: Math.max(distance - radius * 4, distance / 1000),
		far: distance + radius * 4
	};
}

/**
 * The sides of the box in the file's own axes: STL and 3MF are Z-up, and the
 * viewer turned them Y-up ((x, y, z) became (x, z, -y)).
 */
export function fileAxesSize(box: Box, format: ModelFormat): Vec3 {
	const x = box.max[0] - box.min[0];
	const y = box.max[1] - box.min[1];
	const z = box.max[2] - box.min[2];
	return format === 'stl' || format === '3mf' ? [x, z, y] : [x, y, z];
}

/** The size line's numbers: three sides to 3 significant digits, and the triangles. */
export function sizeFigures(
	size: Vec3,
	triangles: number,
	locale: string
): { x: string; y: string; z: string; triangles: string } {
	const side = new Intl.NumberFormat(locale, { maximumSignificantDigits: 3 });
	const whole = new Intl.NumberFormat(locale);
	return {
		x: side.format(size[0]),
		y: side.format(size[1]),
		z: side.format(size[2]),
		triangles: whole.format(triangles)
	};
}
