package model3d

// fixedBytes is the part of MemoryNeed that does not follow the file: the
// 2 048² raster in NRGBA and its float32 z-buffer (32 MiB), the encoding of
// the thumbnails, and readerBytes for the readers' own buffers and small
// files.
const fixedBytes = 48 << 20

// readerBytes is the share of fixedBytes a reader may use whatever the
// size: its line and block buffers, the decoders of a 3MF, and the JSON of
// a small glTF.
const readerBytes = 4 << 20

// meshBytes is what one triangle costs at most in a Mesh: three vertices
// of three float32 and three uint32 indices.
const meshBytes = 12*3 + 12

// MemoryNeed is the most memory Read and Render take for such a file, for
// the shared budget, before anything is read.
//
// Beyond the fixed part, the share is a factor of the size, never more than
// a Mesh of MaxTriangles:
//   - STL 1: a binary triangle is 50 bytes and a text facet at least 54,
//     for 48 in the Mesh, which is allocated once, at its exact size;
//   - OBJ 6: a fan index of 2 bytes ("1 ") is a triangle of 12 bytes, and
//     the Mesh is allocated once, at its exact size;
//   - GLB 3 and .gltf 4: the JSON, its decoding, the base64 buffers of a
//     .gltf, and the Mesh are charged before they are allocated, and a file
//     that needs more (instances, nodes) is ErrTooLarge;
//   - 3MF: the bound by triangles, charged the same way, since a zip of a
//     few kilobytes can hold millions of triangles.
func MemoryNeed(f Format, size int64, lim Limits) int64 {
	capBytes, ok := mul(max(int64(lim.MaxTriangles), 0), meshBytes)
	if !ok {
		capBytes = 1 << 62
	}
	var factor int64
	switch f {
	case STL:
		factor = 1
	case OBJ:
		factor = 6
	case GLB:
		factor = 3
	case GLTF:
		factor = 4
	case ThreeMF:
		return fixedBytes + capBytes
	default:
		return fixedBytes
	}
	part, ok := mul(max(size, 0), factor)
	if !ok {
		part = capBytes
	}
	return fixedBytes + min(part, capBytes)
}
