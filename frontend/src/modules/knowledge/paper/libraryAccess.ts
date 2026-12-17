// A single document or a write can be forbidden even when library reads are
// still allowed. Stop the operation and recheck the authoritative library.
export function needsAccessCheck(error: unknown) {
    const failure = error as { response?: {status?: number}; status?: number; message?: string } | null;
    const status = failure?.response?.status ?? failure?.status;
    return status === 401 || status === 403 || status === 404 || failure?.message === 'STALE_AUTH_SESSION';
}
