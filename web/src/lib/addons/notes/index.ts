import { MOCK_API } from '#lib/api/index.ts';
import { createNotesApi } from './client.ts';
import { createMockNotesApi } from './mock.ts';
import type { NotesApi } from './types';

/**
 * The Notes API the screens use: the real one, or the in-memory one for
 * `npm run dev:mock`. Only the Notes chunk imports this file.
 */
export const notesApi: NotesApi = MOCK_API ? createMockNotesApi() : createNotesApi();
