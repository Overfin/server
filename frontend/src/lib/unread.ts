// Reading a card's settings: a part this server doesn't have (404) is no
// card; any other failure is a card that says why (Unread.svelte).

import { api, ApiError } from './api';
import { message } from './format';

/** Unread is a card's settings that couldn't be read, and why. */
export class Unread {
  constructor(readonly error: string) {}
}

/** read reads a card's settings: null for a part the server doesn't have. */
export const read = <T,>(path: string) =>
  api<T>('GET', path).catch((err) => (err instanceof ApiError && err.status === 404 ? null : new Unread(message(err))));
