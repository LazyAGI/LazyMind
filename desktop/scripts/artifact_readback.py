"""Bounded HTTP reads in byte order. Callers own origin policy and final SHA-256."""
from collections import deque
from concurrent.futures import ThreadPoolExecutor
from http.client import HTTPException
from urllib.error import HTTPError
from urllib.request import Request

RANGE_THRESHOLD = 16 << 20
PART = 4 << 20
WORKERS = 4


def read_body(response, expected, progress):
    remaining = expected
    read = getattr(response, 'read1', response.read)
    while chunk := read(min(64 << 10, remaining + 1)):
        remaining -= len(chunk)
        if remaining < 0:
            raise ValueError('Artifact exceeds expected length')
        if progress:
            progress(len(chunk))
        yield chunk
    if remaining or getattr(response, 'length', 0):
        raise ValueError('Incomplete artifact response')


def read_artifact(fetch, url, size, *, retry=None, progress=None):
    if size < RANGE_THRESHOLD:
        with fetch(url) as response:
            yield from read_body(response, size, progress)
        return

    def request(start):
        end = min(size, start + PART) - 1
        return Request(url, headers={'Range': f'bytes={start}-{end}', 'Accept-Encoding': 'identity'})

    def segment(response, start):
        end = min(size, start + PART) - 1
        expected = f'bytes {start}-{end}/{size}'
        if response.status != 206 or response.headers.get_all('Content-Range') != [expected]:
            raise ValueError('Unexpected artifact range')
        if response.headers.get('Content-Encoding', 'identity').lower() != 'identity':
            raise ValueError('Encoded artifact range')
        return b''.join(read_body(response, end - start + 1, progress))

    with fetch(request(0)) as first:
        if first.status == 200:
            # Some mirrors ignore Range. Consume this one response without reopening it.
            yield from read_body(first, size, progress)
            return
        yield segment(first, 0)

    def read_part(start):
        def read():
            with fetch(request(start)) as response:
                return segment(response, start)
        try:
            return retry(read, 'artifact range') if retry else read()
        except (OSError, HTTPException) as error:
            # A later 404 cannot make a proven-existing immutable object writable.
            # Never let outer retries restart an already verified prefix.
            if isinstance(error, HTTPError):
                error.close()
            raise ValueError(f'Artifact range transfer failed at byte {start}') from None

    with ThreadPoolExecutor(max_workers=WORKERS) as pool:
        pending = deque()
        for start in range(PART, size, PART):
            pending.append(pool.submit(read_part, start))
            if len(pending) == WORKERS:
                yield pending.popleft().result()
        while pending:
            yield pending.popleft().result()
