"""Exercise the compiled artifact in a network-isolated Chromium session."""
import asyncio
import os
from pathlib import Path
from time import monotonic


_VIEWPORTS = ((1440, 900), (1280, 900))
_LAYOUT = """slide => {
  const errors = [], root = document.documentElement;
  if (root.scrollWidth > innerWidth + 2)
    errors.push(['horizontal-overflow', 'document', root.scrollWidth + 'px / ' + innerWidth + 'px']);
  const nav = document.querySelector('nav').getBoundingClientRect();
  if (innerWidth >= 1000 && nav.bottom + scrollY > innerHeight + 2)
    errors.push(['vertical-overflow', 'slide', Math.ceil(nav.bottom + scrollY) + 'px / ' + innerHeight + 'px']);
  const selector = 'h2,.message,.steps > li:not([hidden]),.visual strong,.visual p,.visual code,.bar-label span';
  for (const node of slide.querySelectorAll(selector)) {
    if (!node.innerText.trim()) continue;
    let box = node.getBoundingClientRect();
    const target = node.tagName.toLowerCase() + ' ' + node.textContent.slice(0,32);
    if (box.width === 0 || box.height === 0 || getComputedStyle(node).visibility === 'hidden') {
      errors.push(['hidden-content',target,'正文不可见']); continue;
    }
    const size = parseFloat(getComputedStyle(node).fontSize);
    if (size < 16) errors.push(['small-text', target, size + 'px']);
    if (box.right > innerWidth + 2 || box.left < -2 || node.scrollWidth > node.clientWidth + 2 && node.clientWidth)
      errors.push(['clipped-content', target, '文字超出内容栏或视口']);
    if (box.bottom > innerHeight || box.top < 0) {
      node.scrollIntoView({block:'center',inline:'nearest',behavior:'instant'});
      box = node.getBoundingClientRect();
    }
    for (const fraction of [.15,.5,.85]) {
      const x = Math.floor(box.left + box.width*fraction);
      const y = Math.floor(box.top + Math.min(box.height / 2, 16));
      if (x >= 0 && x < innerWidth && y >= 0 && y < innerHeight) {
        const front = document.elementFromPoint(x,y);
        if (front && !node.contains(front) && !front.contains(node)) {
          errors.push(['occluded-content',target,'被 ' + front.tagName.toLowerCase() + ' 遮挡']);
          break;
        }
      }
    }
  }
  const visible = Array.from(slide.querySelectorAll('.steps > li')).filter(el => !el.hidden);
  const expected = (visible[0]?.dataset.targets || '').split(' ').filter(Boolean).sort().join(' ');
  const actual = Array.from(slide.querySelectorAll('.highlighted')).map(el => el.dataset.element).sort().join(' ');
  if (expected !== actual) errors.push(['highlight-mismatch','visual',expected + ' / ' + actual]);
  if (innerWidth > 700) for (const graph of slide.querySelectorAll('[data-graph]')) {
    const paths = [...graph.querySelectorAll('svg.wiring path')];
    const edges = [...graph.querySelectorAll('[data-outgoing]')]
      .reduce((n, el) => n + el.dataset.outgoing.split(' ').filter(Boolean).length, 0);
    if (paths.length !== edges || paths.some(path => path.getTotalLength() < 1))
      errors.push(['missing-edge','process',paths.length + ' 条可见连线 / ' + edges + ' 条声明的边']);
  }
  window.scrollTo(0,0);
  return errors;
}"""


def _issue(report, code, slide, viewport, step, target, observation):
    issue_id = f'browser-{slide}-{viewport}-{step}-{code}-{target}'
    if any(item['issue_id'] == issue_id for item in report['issues']):
        return
    report['issues'].append({
        'issue_id': issue_id, 'slide_id': slide, 'severity': 'error', 'category': 'browser',
        'target': f'{viewport} / {step} / {target}', 'observation': str(observation)[:500],
        'missing_link': '', 'evidence': '', 'suggested_action': '检查对应页面、步骤与截图后修订并重新验证。',
    })


async def _viewport(browser, report, url, dest, width, height):
    viewport = f'{width}x{height}'
    ctx = await browser.new_context(
        viewport={'width': width, 'height': height}, offline=True, service_workers='block',
        locale='zh-CN', reduced_motion='reduce', device_scale_factor=1, accept_downloads=False,
    )
    cursor = {'slide': '', 'step': 0}

    def issue(code, target, message):
        _issue(report, code, cursor['slide'], viewport, cursor['step'], target, message)
    try:
        async def isolate(route):
            if (route.request.url == url and route.request.is_navigation_request()
                    and route.request.resource_type == 'document'):
                await route.continue_()
            else:
                issue('external-resource', route.request.resource_type, route.request.url)
                await route.abort()
        await ctx.route('**/*', isolate)
        page = await ctx.new_page()
        page.set_default_timeout(4500)
        page.on('pageerror', lambda exc: issue('page-error', 'javascript', str(exc)))
        page.on('console', lambda msg: issue('console-error', 'console', msg.text) if msg.type == 'error' else None)
        page.on('requestfailed', lambda req: issue('failed-request', req.resource_type, req.url))
        await page.goto(url, wait_until='load')

        async def capture_state(state, page_number):
            name = f'{width}-{state}-{page_number:03d}.png'
            await page.screenshot(path=str(dest / name), full_page=False, animations='disabled')
            report['screenshots'].append({'slide_id': cursor['slide'], 'page': page_number,
                                          'step': 0, 'state': state, 'viewport': viewport,
                                          'path': str(dest / name)})
        root = page.locator('html')
        if await root.get_attribute('data-deck-ready') != 'true':
            issue('initialization', 'document', '演示控制未初始化')
            return
        include_notes = await root.get_attribute('data-notes') != '0'
        include_appendix = await root.get_attribute('data-appendix') != '0'
        slides = page.locator('main > [data-slide]')
        total = await slides.count()
        if not total:
            issue('empty-deck', 'main', '没有可呈现的页面')
            return
        await page.evaluate('document.fonts.ready.then(() => true)')
        if total > 1:
            await page.locator('#next').click()
            if not await slides.nth(1).is_visible():
                issue('navigation', '下一页按钮', '按钮未切换到第二页')
            await page.locator('#prev').click()
        for index in range(total):
            slide = slides.nth(index)
            cursor.update(slide=await slide.get_attribute('data-slide-id') or str(index + 1), step=0)
            if index:
                await page.keyboard.press('ArrowRight')
            if not await slide.is_visible():
                issue('navigation', '下一页', '未进入预期页面')
                return
            steps = await slide.locator('.steps > li').count()
            visual = slide.locator('.illustration')
            bounds = await visual.bounding_box()
            within_budget = bounds and 0 < bounds['width'] <= 3000 and 0 < bounds['height'] <= 7500
            first_visual = await visual.screenshot(animations='disabled') if steps > 1 and within_budget else None
            if steps > 1:
                await page.evaluate('document.activeElement.blur()')
                await page.keyboard.press('Space')
                if await slide.get_attribute('data-step') != '1':
                    issue('keyboard-step', '空格', '空格没有推进到第二步')
                await page.locator('#reset').click()
            for step in range(max(1, steps)):
                cursor['step'] = step + 1
                if step:
                    await page.locator('#step').click()
                if await slide.get_attribute('data-step') != str(step):
                    issue('step-advance', '下一步', '当前步骤与预期不符')
                await page.evaluate('window.scrollTo(0, 0)')
                for code, target, message in await slide.evaluate(_LAYOUT):
                    issue(code, target, message)
                name = f'{width}-page-{index+1:03d}-step-{step+1:03d}.png'
                oversized = await page.evaluate(
                    'document.documentElement.scrollHeight > 7500 || document.documentElement.scrollWidth > 3000'
                )
                if oversized:
                    issue('oversized-page', 'slide', '页面超出截图预算 3000×7500px，已仅截取视口。')
                    full_page = False
                else:
                    full_page = True
                await page.screenshot(path=str(dest / name), full_page=full_page, animations='disabled')
                report['screenshots'].append({'slide_id': cursor['slide'], 'page': index + 1,
                                              'step': step + 1, 'viewport': viewport, 'path': str(dest / name)})
                for item in report['issues']:
                    if item['slide_id'] == cursor['slide'] and item['target'].startswith(f'{viewport} / {step+1} /'):
                        item['evidence'] = str(dest / name)
            notes = slide.locator('[data-speaker-notes]')
            if bool(await notes.count()) != include_notes:
                issue('speaker-notes', '讲者备注', '备注与交付选项不一致')
            if await notes.count():
                await notes.locator('summary').click()
                if not await notes.evaluate('el => el.open && el.querySelector("p").innerText.trim().length > 0'):
                    issue('speaker-notes', '讲者备注', '没有展开有效讲稿')
                await notes.scroll_into_view_if_needed()
                await capture_state('notes', index + 1)
            await page.locator('#reset').click()
            if (await slide.get_attribute('data-step') != '0'
                    or await slide.locator('[data-speaker-notes][open]').count()):
                issue('reset', '重置本页', '步骤或备注没有恢复初始状态')
            if any(row[0] == 'highlight-mismatch' for row in await slide.evaluate(_LAYOUT)):
                issue('reset-highlight', '重置本页', '重置后未恢复第一步的视觉高亮')
            if first_visual is not None and await visual.screenshot(animations='disabled') != first_visual:
                issue('reset-image', '重置本页', '重置后的图像与本页初始图像不一致')
        if total > 1:
            await page.keyboard.press('ArrowLeft')
            if not await slides.nth(total - 2).is_visible():
                issue('keyboard-navigation', '上一页', '左方向键没有回到前一页')
        await page.locator('#mode').click()
        all_visible = await slides.evaluate_all(
            'els => els.every(el => !el.hidden && [...el.querySelectorAll(".steps li")].every(s => !s.hidden))'
        )
        if not all_visible:
            issue('reading-mode', '会后阅读', '未展开全部页面或步骤')
        await page.evaluate('window.scrollTo(0, 0)')
        await capture_state('reading', 0)
        appendix = page.locator('#appendix')
        if bool(await appendix.count()) != include_appendix:
            issue('appendix', '附录', '附录与交付选项不一致')
        if await appendix.count():
            await appendix.locator('summary').click()
            if not await appendix.evaluate('el => el.open && el.querySelector("div").innerText.trim().length > 0'):
                issue('appendix', '附录', '附录内容没有展开')
            await appendix.scroll_into_view_if_needed()
            await capture_state('appendix', 0)
        await page.locator('#mode').click()
        if await slides.evaluate_all('els => els.filter(el => !el.hidden).length') != 1:
            issue('presentation-mode', '返回演示', '未恢复单页演示')
        if await page.locator('details[open]').count():
            issue('presentation-mode', '返回演示', '返回演示时没有收起备注或附录')
        report['checked_viewports'].append(viewport)
    except Exception as exc:
        issue('interaction-failed', 'browser', exc)
    finally:
        await ctx.close()


async def verify_html(path, output_dir) -> dict:
    """Verify actual browser output. Missing dependencies cannot produce a passing report."""
    start = monotonic()
    report = {'status': 'failed', 'issues': [], 'screenshots': [], 'checked_viewports': []}
    try:
        from playwright.async_api import async_playwright
    except ImportError as exc:
        report['status'] = 'unavailable'
        _issue(report, 'browser-unavailable', '', '', 0, 'playwright', exc)
        report['elapsed_seconds'] = round(monotonic() - start, 2)
        return report

    async def check():
        source = Path(path).resolve(strict=True)
        dest = Path(output_dir).resolve()
        dest.mkdir(parents=True, exist_ok=True)
        async with async_playwright() as playwright:
            executable = os.environ.get('LAZYMIND_EXPLAINER_BROWSER_EXECUTABLE') or None
            try:
                browser = await playwright.chromium.launch(executable_path=executable, timeout=15000)
            except Exception as exc:
                report['status'] = 'unavailable'
                _issue(report, 'browser-unavailable', '', '', 0, 'chromium', exc)
                return
            try:
                results = await asyncio.gather(
                    *(_viewport(browser, report, source.as_uri(), dest, width, height) for width, height in _VIEWPORTS),
                    return_exceptions=True,
                )
                for (width, height), result in zip(_VIEWPORTS, results):
                    if isinstance(result, Exception):
                        _issue(report, 'verification-error', '', f'{width}x{height}', 0, 'browser', result)
            finally:
                await browser.close()
            if len(report['checked_viewports']) == len(_VIEWPORTS) and not report['issues']:
                report['status'] = 'passed'
    try:
        timeout = max(1, int(os.environ.get('LAZYMIND_EXPLAINER_BROWSER_TIMEOUT_SECONDS', '120')))
        await asyncio.wait_for(check(), timeout)
    except asyncio.TimeoutError:
        _issue(report, 'deadline', '', '', 0, 'browser', '真实浏览器验证未在总时间预算内完成。')
    except Exception as exc:
        _issue(report, 'verification-error', '', '', 0, 'browser', exc)
    report['screenshots'].sort(key=lambda item: (item['viewport'], item['page'], item['step']))
    report['checked_viewports'].sort()
    report['elapsed_seconds'] = round(monotonic() - start, 2)
    return report
