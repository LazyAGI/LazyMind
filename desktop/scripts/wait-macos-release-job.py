"""Wait for a peer in this Actions attempt without taking its credentials or runner."""
import json
import os
import subprocess
import sys
import time


BUILD = 'Build macOS arm64 DMG'
PUBLISH = 'Publish signed macOS update'
CHECKPOINTS = {
    'installer': 'Upload macOS installer handoff',
    'evidence': 'Upload verified macOS upgrade paths',
    'smoke': 'Confirm installed upgrade report',
}


def reached(jobs, checkpoint):
    def named(job, suffix):
        return job['name'] == suffix or job['name'].endswith(' / ' + suffix)

    for job in jobs:
        if checkpoint == 'published':
            if not (named(job, PUBLISH + ' / publish') or named(job, PUBLISH)):
                continue
            if job['conclusion'] == 'success' and named(job, PUBLISH + ' / publish'):
                return True
        else:
            if not named(job, BUILD):
                continue
            for step in job.get('steps') or ():
                if step['name'] == CHECKPOINTS[checkpoint]:
                    if step['conclusion'] == 'success':
                        return True
                    if step['status'] == 'completed':
                        raise RuntimeError(f"{step['name']}: {step['conclusion']}")
        if job['status'] == 'completed':
            raise RuntimeError(f"{job['name']} finished ({job['conclusion']}) without the required {checkpoint} checkpoint")
    return False


def wait(checkpoint):
    if checkpoint not in (*CHECKPOINTS, 'published'):
        raise ValueError('Unknown release checkpoint')
    run = os.environ['GITHUB_RUN_ID']
    attempt = os.environ['GITHUB_RUN_ATTEMPT']
    endpoint = f"repos/{os.environ['GITHUB_REPOSITORY']}/actions/runs/{run}/attempts/{attempt}/jobs?per_page=100"
    print(f'Waiting for {checkpoint} in run {run}, attempt {attempt}', flush=True)
    failures = 0
    while True:  # Bounded by the calling step's timeout-minutes.
        result = subprocess.run(['gh', 'api', '--paginate', '--slurp', endpoint], capture_output=True, text=True)
        if result.returncode:
            failures += 1
            if failures >= 3:
                raise RuntimeError('Could not read jobs for this run attempt: ' + result.stderr.strip())
        else:
            failures = 0
            jobs = [job for page in json.loads(result.stdout) for job in page['jobs']]
            if reached(jobs, checkpoint):
                print(f'{checkpoint} succeeded', flush=True)
                return
        time.sleep(20)


if __name__ == '__main__':
    wait(sys.argv[1])
