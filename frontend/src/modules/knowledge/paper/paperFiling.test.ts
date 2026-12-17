import { expect, it } from 'vitest';
import { paperFixture } from './__tests__/fixtures';
import { filingPaths, filingScope } from './paperFiling';

it('distinguishes a direct membership from the inclusive parent view', () => {
    const paper = paperFixture({ folderId: 'child', collectionIds: ['child', 'other'] });
    expect(filingScope([paper], 'parent').source).toBeNull();
    expect(filingScope([paper], 'other').source).toBe('other');
    const mixed = filingScope([paper, paperFixture({ folderId: 'child' })], 'parent');
    expect(mixed.source).toBe('child');
    expect(Object.fromEntries(mixed.counts)).toEqual({ child: 2, other: 1 });
    expect(filingPaths([{ id: 'parent', name: 'AI' }, { id: 'child', parentId: 'parent', name: 'Agent' }]).get('child')).toBe('AI / Agent');
});
