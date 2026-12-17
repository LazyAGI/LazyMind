// Node with native TypeScript support. Pass the three document-ir.json paths
// explicitly so the replay never has to enumerate a user's libraries.
import { readFileSync } from 'node:fs';
import assert from 'node:assert/strict';
import { originalEvidence, evidenceTerms, formatEvidence } from '../src/modules/knowledge/paper/originalEvidence.ts';

const cases = [
  ['FA4', '7c053b2b45a9d7da93b21f7dbe16ff8a927a9dc7e92537a034ca58a4eb5f10eb',
    [['1613 Python',1], ['semaphore counter',12], ['DSMEM 3328 2688',11]]],
  ['mHC', 'd849f4709ed29bfb2751f51e24dc836403f31271d1764dddfba0768d326a75d9',
    [['identity overhead decade',1], ['gradient 0.021',12], ['MATH 26.4 26.0',13]]],
  ['FA3', '3d05ca102802e6b8ebbae5181efe777b7d258cd75e2fe9cca209efd2f5e6c6cb',
    [['740 35% PFLOPs',1], ['rotary quantization bandwidth',8], ['Pipelining 4.105 661',11]]],
];
const inputs = new Map();
for (const path of process.argv.slice(2)) {
  const doc = JSON.parse(readFileSync(path,'utf8'));
  inputs.set(doc.source_sha256,doc);
}
for (const [paper, hash, queries] of cases) {
  const doc = inputs.get(hash);
  assert.ok(doc, 'Missing '+paper+' document-ir.json for source SHA256 '+hash);
  for (const [query, page] of queries) {
    const hits = originalEvidence(doc, evidenceTerms(query));
    assert.deepEqual(hits.passages.map(p => p.page), [page], paper + ' ' + query);
    for (const [, otherHash] of cases) {
      if (otherHash !== hash) assert.equal(originalEvidence(inputs.get(otherHash), evidenceTerms(query)).count, 0,
        query + ' matched a different paper');
    }
    const rows = hits.passages[0].rows?.map(row => row.map(cell => cell.value));
    if (query.startsWith('MATH')) assert.deepEqual(rows?.slice(1), [['# Shots','4-shot'],['27B w/ HC','26.4'],['27B w/ mHC','26.0']]);
    if (query.startsWith('DSMEM')) assert.deepEqual(rows?.slice(1), [['Shared memory (dS DSMEM)','0','384'],['Total shared memory','3328','2688']]);
    if (query.startsWith('Pipelining')) assert.deepEqual(rows?.map(row => row.slice(1)), [
      ['Time','TFLOPs/s'], ['3.538 ms','661'], ['4.021 ms','582'], ['4.105 ms','570'],
    ]);
    console.log(paper, query, 'page', page);
  }
  if (paper === 'mHC') {
    const ablation = originalEvidence(doc, evidenceTerms('-0.022 -0.025 -0.027'));
    assert.deepEqual(ablation.passages.map(p => p.page), [6]);
    const hit = ablation.passages[0];
    assert.deepEqual(hit.rows?.slice(1).map(row => row.map(cell => cell.value)), [
      ['√','','','-0.022'], ['√','√','','-0.025'], ['√','√','√','-0.027'],
    ]);
    assert.ok(formatEvidence({title:paper}, hit).includes('| √ | √ |  | -0.025 |'));
  }
  assert.equal(originalEvidence(doc, evidenceTerms('1613 semaphore')).count, 0, paper);
}
