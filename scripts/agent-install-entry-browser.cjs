const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const assert = require('node:assert/strict'), fs = require('node:fs/promises'), path = require('node:path'), crypto = require('node:crypto');
(async () => {
  const base = process.env.UI_BASE_URL, kind = process.env.QA_INSTALL_CASE;
  assert.match(base, /^http:\/\/127\.0\.0\.1:\d+$/);
  assert.ok(['candidate','stable','missing','settings'].includes(kind));
  const output = path.join(process.env.QA_ARTIFACT_DIR, kind);
  await fs.mkdir(output, { recursive: true });
  const browser = await chromium.launch({ headless: true, channel: process.env.PLAYWRIGHT_CHANNEL || 'msedge' });
  const originalIndex=await fs.readFile(path.join(__dirname,'../internal/webui/dist/index.html'),'utf8');
  const hash=text=>crypto.createHash('sha256').update(text).digest('hex');
  assert.ok(!originalIndex.includes('local.adguard.org'));
  const evidence = { case:kind, backend:'actual Cookie/CSRF/Gin/Store and embedded assets', embedded_index_sha256:hash(originalIndex), delivered_documents:[], views:[], blocked_foreign_requests:[], allowed_foreign_requests:0, page_errors:[], tokens_or_cookies_recorded:false, passed:false };
  try {
    const views = kind === 'candidate' ? ['light','dark'].flatMap(theme=>[360,768,1440].map(width=>({theme,width}))) : [{theme:'light',width:1440}];
    for (const {theme,width} of views) {
      const context = await browser.newContext({ viewport:{width,height:1100}, colorScheme:theme, acceptDownloads:true });
      // Every browser fetch is restricted to the owned loopback fixture.
      await context.route('**/*', route => {
        const u = new URL(route.request().url());
        if (u.origin === base || u.protocol === 'blob:' || u.protocol === 'data:') return route.continue();
        evidence.blocked_foreign_requests.push({method:route.request().method(),host:u.hostname,resource_type:route.request().resourceType(),blocked:true});
        return route.abort('blockedbyclient');
      });
      await context.addInitScript(theme => {
        localStorage.setItem('myprobe-theme',theme);
        window.__testCopies = [];
        Object.defineProperty(navigator,'clipboard',{configurable:true,value:{writeText:async value=>{window.__testCopies.push(value);}}});
      }, theme);
      const login = await context.request.post(base+'/api/v1/auth/login',{data:{username:'admin',password:'local-install-entry-fixture-only'}});
      assert.equal(login.status(),200);
      if(kind==='settings') {
        const csrf=(await login.json()).csrf_token;
        const settings=(await (await context.request.get(base+'/api/v1/admin/site-settings')).json()).settings;
        const rejected=await context.request.patch(base+'/api/v1/admin/site-settings',{headers:{'X-CSRF-Token':csrf},data:{...settings,agent_url:'https://agent.invalid/tenant?version=latest'}});
        assert.equal(rejected.status(),400);
        const saved=await context.request.patch(base+'/api/v1/admin/site-settings',{headers:{'X-CSRF-Token':csrf},data:{...settings,agent_url:'https://agent.invalid/main/install.sh'}});
        assert.equal(saved.status(),200);
      }
      const page = await context.newPage();
      page.on('pageerror',e=>evidence.page_errors.push(e.message));
      const injected = '?version=latest&installer_url=https%3A%2F%2Fdownload.invalid%2Fmain%2Finstall.sh&download_url=https%3A%2F%2Fdownload.invalid%2Freleases%2Flatest%2Fdownload&sha256='+'a'.repeat(64);
      const documentResponse=await page.goto(base+'/admin'+injected);
      const delivered=await documentResponse.text();
      evidence.delivered_documents.push({theme,width,sha256:hash(delivered),differs_from_embedded_index:delivered!==originalIndex,contains_adguard_marker:delivered.includes('local.adguard.org')});
      await page.getByRole('heading',{name:'节点管理',exact:true}).waitFor();
      await page.locator('.admin-heading__actions').getByRole('button',{name:/添加节点/}).click();
      const create = page.getByRole('dialog',{name:'添加节点',exact:true});
      await create.getByLabel('名称',{exact:true}).fill(`install-${kind}-${theme}-${width}`);
      const created = page.waitForResponse(r=>new URL(r.url()).pathname==='/api/v1/admin/nodes'&&r.request().method()==='POST');
      await create.getByRole('button',{name:'创建节点',exact:true}).click();
      const result = await (await created).json();
      assert.equal(typeof result.agent_token,'string');
      const dialog = page.getByRole('dialog',{name:/的 Agent 接入$/});
      await dialog.waitFor();
      assert.match(await dialog.innerText(),/自动下载已停用/);
      assert.match(await dialog.innerText(),/SHA256SUMS/);
      assert.equal(await dialog.getByRole('button',{name:'自动安装暂不可用'}).isDisabled(),true);
      assert.equal(await dialog.locator('a[href]').count(),0);
      if(kind==='settings')assert.match(await dialog.locator('.agent-connection-address').innerText(),/https:\/\/agent\.invalid\/main\/install\.sh/);
      assert.doesNotMatch(await dialog.innerText(),/curl\s|wget\s|bash\s+-s|https:\/\/[^\s]*\/releases\//);
      // Even forcing a disabled visual control cannot invoke a removed handler.
      await dialog.getByRole('button',{name:'自动安装暂不可用'}).evaluate(button=>{button.disabled=false;button.click();button.disabled=true;});
      assert.equal(await page.evaluate(()=>window.__testCopies.length),0);
      await dialog.getByRole('button',{name:'仅复制 Token',exact:true}).click();
      assert.equal(await page.evaluate(expected=>window.__testCopies.length===1&&window.__testCopies[0]===expected,result.agent_token),true);
      const download = page.waitForEvent('download');
      await dialog.getByRole('button',{name:'保存中文接入说明',exact:true}).click();
      const guide = await download;
      assert.equal(guide.suggestedFilename(),'MyProbe-Agent-接入说明.zh-CN.md');
      const guidePath=await guide.path(), guideText=await fs.readFile(guidePath,'utf8');
      assert.match(guideText,/固定附件接入说明/);
      assert.match(guideText,/SHA256SUMS/);
      assert.ok(!guideText.includes(result.agent_token));
      assert.doesNotMatch(guideText,/https?:\/\/|curl\s|wget\s/);
      assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth+1),true);
      const bounds=await dialog.boundingBox();assert.ok(bounds&&bounds.x>=0&&bounds.x+bounds.width<=width+1);
      await dialog.screenshot({path:path.join(output,`${theme}-${width}.png`)});
      await dialog.getByRole('button',{name:'完成并关闭',exact:true}).click();
      if (theme==='light'&&width===1440) {
        const card=page.locator('.admin-node-card').filter({hasText:`install-${kind}-${theme}-${width}`});
        await card.getByRole('button',{name:/更多|操作/}).click();
        await card.getByRole('menuitem',{name:'轮换 Token',exact:true}).click();
        await page.getByRole('button',{name:'确认轮换',exact:true}).click();
        await dialog.waitFor();
        assert.equal(await dialog.getByRole('button',{name:'自动安装暂不可用'}).isDisabled(),true);
        assert.equal(await dialog.getByRole('button',{name:'复制一键安装命令'}).count(),0);
        await dialog.getByRole('button',{name:'完成并关闭',exact:true}).click();
        // A stable update comparison is still not artifact authorization.
        await page.goto(base+'/admin?tab=health');
        const release=page.locator('.release-awareness');
        await release.getByRole('heading',{name:'版本与升级'}).waitFor();
        await release.getByRole('button',{name:'检查官方稳定版',exact:true}).click();
        await release.getByText('v1.2.4 · 发布说明',{exact:true}).waitFor();
        assert.equal(await release.locator('pre').count(),0);
        assert.match(await release.innerText(),/版本提醒不包含已核验的安装工件清单/);
      }
      evidence.views.push({theme,width,query_cannot_enable_install:true,automatic_action_disabled:true,forced_click_has_no_handler:true,only_Token_copied:true,guide_downloaded_without_secret:true,overflow:false});
      await context.close();
    }
    // Local response augmentation is evidence of environment interference, not a
    // permitted network exception: every such request stays aborted. Unknown
    // hosts or an unproven injection still fail this check.
    if(evidence.blocked_foreign_requests.length) {
      assert.ok(evidence.delivered_documents.some(d=>d.differs_from_embedded_index&&d.contains_adguard_marker));
      assert.ok(evidence.blocked_foreign_requests.every(r=>r.blocked&&r.host==='local.adguard.org'));
    }
    assert.deepEqual(evidence.page_errors,[]);
    evidence.passed=true;
    console.log(JSON.stringify({case:kind,views:evidence.views.length,allowed_foreign_requests:0,blocked_injected_requests:evidence.blocked_foreign_requests.length,page_errors:0,passed:true}));
  } finally {
    await fs.writeFile(path.join(output,'browser-receipt.json'),JSON.stringify(evidence,null,2)+'\n',{flag:'wx'});
    await browser.close();
  }
})().catch(error=>{console.error(error.message);process.exitCode=1;});
