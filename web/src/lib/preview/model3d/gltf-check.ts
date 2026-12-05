import { MeshError, type MeshLimits } from './mesh.ts';

/*
 * What is checked of a glTF before three's GLTFLoader reads it: the refusals
 * of the server (required extensions, numbers of objects), and the triangles
 * it will draw, counted from the accessors without reading a buffer. The JSON
 * is not parsed when it is over the limit.
 */

/** Each of `meshes`, `nodes` and `accessors` is read up to this many. */
export const MAX_GLTF_OBJECTS = 100_000;

/** Node visits of a scene walk, every instance counted: the server's `maxVisits`. */
export const MAX_GLTF_VISITS = 1_000_000;

/**
 * Primitives of the scene, every instance counted: for each node visit, the primitives
 * of its mesh, those the viewer leaves out too. The loader makes one object per
 * instance on the main thread, so it must not be asked for more: the server's
 * `maxPrimInstances`.
 */
export const MAX_GLTF_PRIM_INSTANCES = 100_000;

/** The required extensions the viewer can do without: materials and texture transforms. */
function allowedExtension(name: string): boolean {
	return name.startsWith('KHR_materials_') || name === 'KHR_texture_transform';
}

const GLB_MAGIC = 0x46546c67; // "glTF"
const CHUNK_JSON = 0x4e4f534a; // "JSON"

/** Whether the bytes are a binary glTF (the server decides the same way, whatever the name). */
export function isGlb(bytes: Uint8Array): boolean {
	if (bytes.length < 12) return false;
	const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
	return view.getUint32(0, true) === GLB_MAGIC && view.getUint32(4, true) === 2;
}

/** The JSON text of a .glb (its first chunk) or of a .gltf (the whole file), within the limit. */
export function gltfJsonText(bytes: Uint8Array, limits: MeshLimits): string {
	if (!isGlb(bytes)) {
		if (bytes.length > limits.maxJSON) throw new MeshError('too_large');
		return new TextDecoder().decode(bytes);
	}
	const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
	const length = view.getUint32(8, true);
	if (length > bytes.length || bytes.length < 20) throw new MeshError('corrupt');
	const chunk = view.getUint32(12, true);
	if (view.getUint32(16, true) !== CHUNK_JSON) throw new MeshError('corrupt');
	if (chunk > limits.maxJSON) throw new MeshError('too_large');
	if (20 + chunk > length) throw new MeshError('corrupt');
	return new TextDecoder().decode(bytes.subarray(20, 20 + chunk));
}

type Json = Record<string, unknown>;

const isObject = (value: unknown): value is Json =>
	typeof value === 'object' && value !== null && !Array.isArray(value);

function list(doc: Json, key: string): unknown[] {
	const value = doc[key];
	if (value === undefined) return [];
	if (!Array.isArray(value)) throw new MeshError('corrupt');
	if (value.length > MAX_GLTF_OBJECTS) throw new MeshError('too_large');
	return value;
}

function index(value: unknown, length: number): number {
	if (!Number.isInteger(value) || (value as number) < 0 || (value as number) >= length) {
		throw new MeshError('corrupt');
	}
	return value as number;
}

/**
 * Checks a parsed glTF and gives the triangles of its scene, every instance
 * counted. Corrupt for a broken reference or a cycle of nodes, too large past
 * the limits, unsupported for a required extension the viewer lacks (Draco,
 * meshopt, quantized meshes).
 */
export function checkGltf(doc: unknown, limits: MeshLimits): { triangles: number } {
	if (!isObject(doc)) throw new MeshError('corrupt');
	const required = doc.extensionsRequired ?? [];
	if (!Array.isArray(required)) throw new MeshError('corrupt');
	for (const name of required) {
		if (typeof name !== 'string' || !allowedExtension(name)) throw new MeshError('unsupported');
	}
	const meshes = list(doc, 'meshes');
	const nodes = list(doc, 'nodes');
	const accessors = list(doc, 'accessors');
	const scenes = list(doc, 'scenes');

	const accessorCount = (at: unknown): number => {
		const accessor = accessors[index(at, accessors.length)];
		if (!isObject(accessor)) throw new MeshError('corrupt');
		const count = accessor.count;
		if (!Number.isInteger(count) || (count as number) < 0) throw new MeshError('corrupt');
		return count as number;
	};

	// What one instance of a mesh adds, worked out at its first visit.
	const meshInfo = new Map<number, { triangles: number; primitives: number }>();
	const infoOfMesh = (at: number): { triangles: number; primitives: number } => {
		const known = meshInfo.get(at);
		if (known !== undefined) return known;
		const mesh = meshes[at];
		if (!isObject(mesh) || !Array.isArray(mesh.primitives)) throw new MeshError('corrupt');
		let sum = 0;
		for (const primitive of mesh.primitives) {
			if (!isObject(primitive) || !isObject(primitive.attributes))
				throw new MeshError('corrupt');
			const mode = primitive.mode ?? 4;
			// As the server: another mode, or no POSITION, leaves the primitive out
			// (counted as an instance, but nothing else of it is looked at).
			if (
				(mode !== 4 && mode !== 5 && mode !== 6) ||
				primitive.attributes.POSITION === undefined
			)
				continue;
			const corners =
				primitive.indices !== undefined
					? accessorCount(primitive.indices)
					: accessorCount(primitive.attributes.POSITION);
			if (mode === 4) sum += Math.floor(corners / 3);
			else if (mode === 5 || mode === 6) sum += Math.max(0, corners - 2);
		}
		const info = { triangles: sum, primitives: mesh.primitives.length };
		meshInfo.set(at, info);
		return info;
	};

	// The triangles under a node, its children included. A node met again on its own
	// path is a cycle; the depth stops at the limit. Every visit counts, as on the
	// server (internal/model3d/gltf.go): nothing is remembered from one visit of a
	// node to the next, so empty nodes shared at every level (2^32 paths in a few
	// bytes) stop at the visit limit, before the loader walks them.
	const onPath = new Set<number>();
	let visits = 0;
	let instances = 0;
	const trianglesOfNode = (at: number, depth: number): number => {
		if (depth > limits.maxDepth || onPath.has(at)) throw new MeshError('corrupt');
		if (++visits > MAX_GLTF_VISITS) throw new MeshError('too_large');
		const node = nodes[at];
		if (!isObject(node)) throw new MeshError('corrupt');
		onPath.add(at);
		let sum = 0;
		if (node.mesh !== undefined) {
			// Checked as the server does, once the mesh is: a broken mesh is corrupt first.
			const info = infoOfMesh(index(node.mesh, meshes.length));
			sum = info.triangles;
			instances += info.primitives;
			if (instances > MAX_GLTF_PRIM_INSTANCES) throw new MeshError('too_large');
		}
		const children = node.children ?? [];
		if (!Array.isArray(children)) throw new MeshError('corrupt');
		for (const child of children) {
			sum += trianglesOfNode(index(child, nodes.length), depth + 1);
			if (sum > limits.maxTriangles) throw new MeshError('too_large');
		}
		onPath.delete(at);
		return sum;
	};

	// The scene read: `scene`, else the first, else every node no other node holds.
	let roots: number[];
	const sceneAt = doc.scene ?? (scenes.length > 0 ? 0 : undefined);
	if (sceneAt !== undefined) {
		const scene = scenes[index(sceneAt, scenes.length)];
		if (!isObject(scene)) throw new MeshError('corrupt');
		const sceneNodes = scene.nodes ?? [];
		if (!Array.isArray(sceneNodes)) throw new MeshError('corrupt');
		roots = sceneNodes.map((n) => index(n, nodes.length));
	} else {
		const held = new Set<number>();
		for (const node of nodes) {
			if (isObject(node) && Array.isArray(node.children)) {
				for (const child of node.children) held.add(index(child, nodes.length));
			}
		}
		roots = nodes.map((_, i) => i).filter((i) => !held.has(i));
	}
	let triangles = 0;
	for (const root of roots) {
		triangles += trianglesOfNode(root, 1);
		if (triangles > limits.maxTriangles) throw new MeshError('too_large');
	}
	// As the server (internal/model3d/gltf.go): a scene with no triangle is not a model.
	if (triangles === 0) throw new MeshError('corrupt');
	return { triangles };
}

/** `gltfJsonText`, parsed, then `checkGltf`. */
export function checkGltfBytes(bytes: Uint8Array, limits: MeshLimits): { triangles: number } {
	const text = gltfJsonText(bytes, limits);
	let doc: unknown;
	try {
		doc = JSON.parse(text);
	} catch {
		throw new MeshError('corrupt');
	}
	return checkGltf(doc, limits);
}
