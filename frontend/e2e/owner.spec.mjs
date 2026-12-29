// Uses only a temporary instance built by this checkout. No existing DB or SMTP.
import {test,expect} from "@playwright/test";
import {spawn} from "node:child_process";
import {createHash,randomUUID} from "node:crypto";
import {createServer} from "node:net";
import {once} from "node:events";
import {setTimeout as pause} from "node:timers/promises";
import {pathToFileURL} from "node:url";
import fs from "node:fs";
import path from "node:path";
import os from "node:os";

const bin=process.env.AFTERGLOW_TEST_BIN;
const mode=process.env.AG_TEST_MAIL || "debug";
test.skip(!bin,"Set AFTERGLOW_TEST_BIN to a locally compiled binary");
test.setTimeout(190000);
test.use({locale:"zh-CN",acceptDownloads:true,serviceWorkers:"block",viewport:{width:1360,height:900}});

async function listen(server){
  server.listen(0,"127.0.0.1");
  await once(server,"listening");
  return server.address().port;
}
function inbox(messages,acceptance){
  // Test-only receiver. It only accepts the fixture mailbox and never relays.
  return createServer(socket=>{
    let raw="",data=false,body=[];
    socket.setTimeout(8000,()=>socket.destroy());
    socket.on("error",()=>{});
    const send=s=>socket.write(s+"\r\n");
    send("220 localhost ESMTP");
    socket.setEncoding("utf8");
    socket.on("data",chunk=>{
      raw+=chunk;
      while(raw.includes("\r\n")){
        const split=raw.indexOf("\r\n"),line=raw.slice(0,split);raw=raw.slice(split+2);
        if(data){
          if(line==="."){ messages.push(body.join("\r\n")); data=false;body=[];acceptance.then(()=>send("250 queued")); }
          else body.push(line);
        }else if(/^(EHLO|HELO) /.test(line)) send("250 localhost");
        else if(/^RCPT TO:/i.test(line)&& !/<friend@example\.invalid>/i.test(line))send("550 fixture only");
        else if(line==="DATA"){data=true;send("354 start input");}
        else if(line==="QUIT")socket.end("221 bye\r\n");
        else send("250 ok");
      }
    });
  });
}

test("owner, witness, signed handoff, isolated reader and confirmation",async({page,context},info)=>{
  const root=process.env.AG_EVIDENCE?path.resolve(process.env.AG_EVIDENCE):info.outputPath("evidence");
  fs.mkdirSync(root,{recursive:true,mode:0o700});
  const home=fs.mkdtempSync(path.join(os.tmpdir(),"ag-ui-"));
  const log=fs.openSync(path.join(home,"app.log"),"wx",0o600);
  const boot="AGBOOT-fixture-"+randomUUID(),pass="local-"+randomUUID(),vault="fixture-"+randomUUID();
  let releaseReceipt;
  const acceptance=new Promise(resolve=>{releaseReceipt=resolve});
  const messages=[],receiver=inbox(messages,acceptance);
  const smtp=mode==="smtp";
  const relay=await listen(receiver);
  const allocation=createServer(),port=await listen(allocation);
  await new Promise(done=>allocation.close(done));
  const origin="http://127.0.0.1:"+port;
  const app=spawn(path.resolve(bin),[],{cwd:home,env:{PATH:"/usr/bin:/bin",HOME:home,
    AFTERGLOW_ADDR:"127.0.0.1:"+port,AFTERGLOW_DB_PATH:path.join(home,"fixture.db"),AFTERGLOW_BOOTSTRAP_TOKEN:boot,
    ...(smtp?{AFTERGLOW_SMTP_HOST:"127.0.0.1",AFTERGLOW_SMTP_PORT:String(relay),AFTERGLOW_SMTP_ALLOW_ANONYMOUS:"true",
      AFTERGLOW_SMTP_FROM:"AfterGlow <owner@example.invalid>"}:{AFTERGLOW_DEBUG_WORKBENCH:"true"})},stdio:["ignore",log,log]});
  const evidence={build:createHash("sha256").update(fs.readFileSync(bin)).digest("hex"),mode,steps:[],errors:[],requests:[],layout:[],outside:[],latency:[]};
  const phase=msg=>{evidence.steps.push(msg);console.log("PASS",msg)};
  const button=(name,scope=page)=>scope.getByRole("button",{name,exact:typeof name==="string"});
  const link=name=>page.getByRole("link",{name,exact:typeof name==="string"});
  const click=async(name,scope=page)=>button(name,scope).click();
  const text=(s,scope=page)=>scope.getByText(s,{exact:true});
  const dialog=page.getByRole("dialog");
  const close=async()=>{
    await expect(dialog).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
  };
  const genericPath=url=>new URL(url).pathname.replace(/[a-z0-9-]{30,}/gi,"{id}");
  const downloaded=async(name,filename,scope=page)=>{
    const pending=page.waitForEvent("download",{timeout:10000});
    await click(name,scope);
    const file=await pending;
    await file.saveAs(path.join(home,filename));
    expect(fs.statSync(path.join(home,filename)).size).toBeGreaterThan(60);
    return path.join(home,filename);
  };
  const req=async(method,match,act,status=[200,201])=>{
    const expected=page.waitForResponse(r=>r.request().method()===method&&match.test(new URL(r.url()).pathname),{timeout:14000});
    const start=performance.now();
    const [,res]=await Promise.all([act(),expected]);
    evidence.latency.push({path:genericPath(res.url()),ms:Math.round(performance.now()-start)});
    expect(status).toContain(res.status());
    return (await res.json()).data;
  };
  const layout=async(name,w=1360,h=900,full=true)=>{
    await page.setViewportSize({width:w,height:h});
    await page.evaluate(async()=>{await document.fonts.ready;await new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r)))});
    const size=await page.evaluate(()=>({viewport:innerWidth,width:document.documentElement.scrollWidth,
      height:document.documentElement.scrollHeight,images:[...document.images].filter(i=>i.complete&&!i.naturalWidth).length,
      clipped:[...document.querySelectorAll("button,a,h1,h2,summary,main,input[type=date],[role=dialog]")].filter(i=>i.offsetWidth>1&&i.scrollWidth>i.clientWidth+3&&getComputedStyle(i).overflowX==="hidden").map(i=>i.tagName+" "+i.className.slice(0,22))}));
    evidence.layout.push({name,...size});
    await page.screenshot({path:path.join(root,name+"-"+w+".png"),fullPage:full,animations:"disabled",
      mask:[page.locator('input[type="password"]:visible,.print-area code,.print-area img,pre,[data-sensitive]')],maskColor:"#dedbd5"});
    expect(size.width).toBeLessThanOrEqual(w+1);
    expect(size.images).toBe(0);
    expect(size.clipped).toHaveLength(0);
  };
  await context.route("**/*",route=>{
    const u=new URL(route.request().url());
    if([origin].includes(u.origin)||["about:","data:","blob:","file:"].includes(u.protocol))return route.continue();
    evidence.outside.push(u.protocol);return route.abort();
  });
  page.on("pageerror",e=>evidence.errors.push(e.name));
  page.on("response",r=>{if(r.url().startsWith(origin+"/api/"))evidence.requests.push([r.request().method(),genericPath(r.url()),r.status()])});
  page.setDefaultTimeout(7500);
  try{
    for(let i=0;i<60;i++){
      if(app.exitCode!==null)throw Error("test service did not start");
      try{const r=await fetch(origin+"/readyz");if((await r.json()).data.ready)break;}catch{}
      await pause(100);
    }
    expect(fs.existsSync(path.join(home,"fixture.db"))).toBeTruthy();
    await page.goto(origin+"/");
    await expect(button("进入信札")).toBeVisible();
    await expect(dialog.getByRole("heading",{name:"见字如面",exact:true})).toBeVisible();
    await expect(dialog.getByRole("link",{name:"拆开样信"})).toBeVisible();
    await expect(dialog.locator("svg .opening-arch-stroke")).toHaveCount(1);
    for(const [w,h] of [[1360,900],[390,844],[320,568]]){
      await layout("welcome",w,h);
      const enter=await button("进入信札").boundingBox();
      const sample=dialog.getByRole("link",{name:"拆开样信"});
      const secondary=await sample.boundingBox();
      expect(secondary.y).toBeGreaterThanOrEqual(enter.y+enter.height);
      expect(Math.abs(secondary.x+secondary.width/2-enter.x-enter.width/2)).toBeLessThan(2);
      expect(secondary.height).toBeGreaterThanOrEqual(44);
      await expect(sample).toHaveCSS("border-top-width","0px");
    }
    await expect(page.locator("html")).toHaveCSS("overflow-y","hidden");
    await page.mouse.move(26,483);
    await page.mouse.wheel(0,660);
    await click("进入信札");
    await expect(dialog).toHaveCount(0);
    await expect(page.locator("html")).not.toHaveCSS("overflow-y","hidden");
    await expect(page.locator("#setup-name")).toBeAttached();
    expect(await page.evaluate(()=>window.scrollY)).toBe(0);
    await page.setViewportSize({width:1360,height:900});
    await page.locator("#setup-bootstrap").fill(boot);
    await page.locator("#setup-name").fill("小北");
    await page.locator("#setup-email").fill("owner@example.invalid");
    await page.locator("#setup-login-password").fill(pass);
    await click(/下一步.*信匣/);
    await click("自己改");
    await page.locator("#setup-custom-vault-password").fill(vault);
    await click("完成");
    await page.getByRole("radio",{name:"使用邮箱和密码"}).check();
    await click(/下一步.*应急卡/);
    await downloaded(/下载恢复卡/,"recovery.pdf",dialog);
    await downloaded(/下载撤回卡/,"withdrawal.pdf",dialog);
    await dialog.getByRole("checkbox",{name:/已保存信匣主密码/}).check();
    await dialog.getByRole("checkbox",{name:/把两张应急卡分开/}).check();
    await click(/核对信息/,dialog);
    await req("POST",/\/auth\/setup$/,()=>click("确认开通",dialog));
    await expect(button("报平安")).toBeVisible();
    await expect(link("添加收信人")).toBeVisible();
    phase("real setup and separate PDF cards");
    await layout("home");await layout("home",390,844);await layout("home",320,640);await layout("home",820,720);
    await page.setViewportSize({width:1360,height:900});
    await page.evaluate(()=>localStorage.removeItem("afterglow:prologue-v4-seen"));
    // Open a separate tab to exercise a restored session without relocking
    // the already unlocked vault in the main test tab.
    const restored=await context.newPage();
    try {
      await restored.goto(origin+"/");
      await expect(restored.getByRole("button",{name:"报平安",exact:true})).toBeVisible();
      await expect(restored.getByRole("dialog")).toHaveCount(0);
      await restored.goto(origin+"/notifications");
      await expect(restored.getByRole("heading",{name:"提醒与自动报平安"})).toBeVisible();
      await expect(restored.getByRole("dialog")).toHaveCount(0);
    } finally { await restored.close(); }
    const nav=page.getByRole("navigation",{name:"主空间"});
    await nav.locator('a[href="/notifications"]').click();
    await expect(page.getByRole("heading",{name:"提醒与自动报平安"})).toBeVisible();
    await expect(dialog).toHaveCount(0);
    await click("账户与更多");
    await page.getByRole("menuitem",{name:"重播开场动画"}).click();
    await expect(dialog).toBeVisible();
    await click("返回原页");
    await expect(dialog).toHaveCount(0);
    await expect(page).toHaveURL(origin+"/notifications");
    await expect(button("账户与更多")).toBeFocused();
    await page.setViewportSize({width:320,height:568});
    await page.getByRole("navigation",{name:"前往设置"}).getByRole("link",{name:/通行密钥/}).click();
    const binding=page.locator("#passkey");
    await expect(binding).toBeFocused();
    await expect.poll(()=>binding.evaluate(el=>el.getBoundingClientRect().top)).toBeLessThan(100);
    await link("此刻").click();
    await expect(button("报平安")).toBeVisible();
    await page.evaluate(async()=>{await new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r)))});
    expect(await page.evaluate(()=>window.scrollY)).toBe(0);
    await page.setViewportSize({width:1360,height:900});
    await nav.locator('a[href="/notifications"]').click();
    await link("设置").click();
    const advanced=page.locator("summary").filter({hasText:"高级时间设置"});
    const tickGap=page.getByLabel("最大调度间隔数值",{exact:true});
    await expect(advanced).toBeVisible();
    await expect(tickGap).toBeHidden();
    await expect(page.getByRole("group",{name:"运行方式",exact:true}).getByRole("button")).toHaveCount(3);
    await click("自定义");
    await expect(page.getByLabel("签到周期数值",{exact:true})).toBeFocused();
    await expect(page.locator("#advanced-policy-fields input[type=number]")).toHaveCount(10);
    await expect(page.getByText(/^折合 /)).toHaveCount(0);
    await tickGap.fill("48");
    await expect(button("自定义")).toHaveAttribute("aria-pressed","true");
    await advanced.click();
    await click("保存设置");
    await expect(tickGap).toBeFocused();
    await expect(page.getByText("最大调度间隔不能大于最大时钟跳变")).toBeInViewport();
    await tickGap.fill("1");
    await expect(button("自定义")).toHaveAttribute("aria-pressed","false");
    const tickUnit=page.getByLabel("最大调度间隔单位",{exact:true});
    await tickUnit.selectOption("minutes");
    await tickGap.fill("1");
    await tickUnit.selectOption("days");
    expect(Math.round(Number(await tickGap.inputValue())*86400)).toBe(60);
    await tickUnit.selectOption("minutes");
    await expect(tickGap).toHaveValue("1");
    await nav.locator('a[href="/"]').click();
    await expect(button("继续编辑",dialog)).toBeFocused();
    await click("继续编辑",dialog);
    await expect(tickGap).toHaveValue("1");
    await expect(tickUnit).toHaveValue("minutes");
    await nav.locator('a[href="/"]').click();
    await click("放弃并离开",dialog);
    await expect(button("报平安")).toBeVisible();
    await expect(dialog).toHaveCount(0);
    phase("signed-in task entry and replay return");
    // Count requests, not just successful responses. The deliberate click below
    // is the positive control for the same observer.
    let checkinCalls=0;
    const countCheckin=request=>{
      if(request.method()==="POST"&&new URL(request.url()).pathname==="/api/v1/pulse/checkin")checkinCalls++;
    };
    page.on("request",countCheckin);
    await page.keyboard.press("Control+k");
    const command=dialog.getByRole("combobox",{name:"搜索快捷操作"});
    await expect(command).toBeFocused();
    await expect(command).toHaveValue("");
    await command.press("Enter");
    await expect(command).toBeFocused();
    await expect(page).toHaveURL(origin+"/");
    await close();
    expect(checkinCalls).toBe(0);
    const checkin=await req("POST",/\/pulse\/checkin$/,()=>click("报平安"));
    page.off("request",countCheckin);
    expect(checkinCalls).toBe(1);
    expect(checkin.status).toBe("ACTIVE");
    await expect(page.getByRole("status").filter({hasText:"已报平安"})).toBeVisible();
    await expect(button("再次报平安")).toBeVisible();
    phase("empty quick switch does not check in; explicit check-in sends one request");
    await click("快捷入口");
    await expect(dialog.getByRole("link",{name:"绑定通行密钥"})).toBeVisible();
    await expect(dialog.locator('a[href="/quick-checkin"]')).toHaveCount(0);
    await expect(dialog.getByText(/本机地址/)).toBeVisible();
    await expect(dialog.locator("img")).toHaveCount(0);
    const ics=await downloaded(/导出 .ics/,"reminder.ics",dialog);
    expect(fs.readFileSync(ics,"utf8")).toContain("BEGIN:VEVENT");
    await close();
    await click("行程延期"); await layout("travel",390,844,false);
    await dialog.locator('input[type="number"],input[inputmode="numeric"]').first().fill("4");
    await req("POST",/\/pulse\/snooze$/,()=>click(/确认延期/,dialog));
    await expect(dialog).toHaveCount(0);
    await expect(text("已延期")).toBeVisible();
    const countPosts=()=>evidence.requests.filter(([method,p])=>method==="POST"&&p.endsWith("/pulse/checkin")).length;
    const beforeCancel=countPosts();
    await click("报平安");
    await expect(dialog).toHaveAccessibleName("结束延期并报平安？");
    await click("保留延期",dialog);
    await expect(dialog).toHaveCount(0);
    await expect(text("已延期")).toBeVisible();
    expect(countPosts()).toBe(beforeCancel);
    await click("行程延期");
    await req("DELETE",/\/pulse\/snooze$/,()=>click("取消延期",dialog));
    await expect(dialog).toHaveCount(0);
    await page.locator('section[aria-label="亲友交接进度"] summary').click();
    await layout("handoff",390,844);
    await page.locator('section[aria-label="亲友交接进度"] summary').click();
    await page.locator('summary').filter({hasText:"交付流程"}).click();
    await page.locator('summary').filter({hasText:"SHA-256"}).click();
    const offline=await downloaded("下载解密器","reader.html");
    phase("check-in, deadline, calendar, device-local guard, snooze and cancel");
    await link("添加收信人").click();
    await expect(dialog.getByLabel(/称呼/)).toBeVisible();
    await close();
    await page.reload();
    await expect(button("添加接收人")).toBeVisible();
    await expect(dialog).toHaveCount(0);
    for(const [w,h] of [[320,640],[390,844]]){
      await layout("people",w,h);
      const sample=page.locator("div").filter({hasText:/^AGCK1-7K3M9/}).last();
      expect(await sample.evaluate(el=>el.clientWidth>0&&el.scrollWidth<=el.clientWidth+1)).toBe(true);
    }
    await click("添加接收人");
    const unlock=dialog.getByLabel("信匣主密码",{exact:true});
    await expect(unlock).toBeVisible();
    await unlock.fill(vault);
    await unlock.press("Enter");
    await dialog.getByLabel(/称呼/).fill("小满");
    await dialog.locator('[type="email"]').fill("friend@example.invalid");
    await req("POST",/\/recipients$/,()=>click("生成应急纸卡",dialog));
    await expect(button("下载 PDF",dialog)).toBeVisible();
    await page.setViewportSize({width:320,height:640});
    await expect.poll(async()=>await dialog.locator("code,dd").evaluateAll(nodes=>nodes.filter(n=>n.scrollWidth>n.clientWidth+1&&n.clientWidth>0).length)).toBe(0);
    await page.setViewportSize({width:390,height:844});
    const code=await dialog.locator("code").allTextContents();
    expect(code).toHaveLength(4);
    const key=code.slice(0,2).join("-"),pub=code[2];
    await downloaded("下载 PDF","friend.pdf",dialog);
    // Cover direct acknowledgement in the SMTP fixture. In debug, leave this
    // same card pending so the real shelf can exercise its handoff entry.
    if(smtp){
      await req("PATCH",/\/recipients\//,()=>click("我已保存或打印",dialog));
      await expect(dialog).toHaveCount(0);
    }else{
      await close();
      await expect(text("待导出纸卡")).toBeVisible();
    }
    await click(/^(预览并导出|查看纸卡)$/);await expect(dialog.locator("code").first()).toHaveText(code[0]);await close();
    await link("此刻").click();
    await link("安排见证").click();
    await expect(dialog.getByLabel("称呼",{exact:false})).toBeVisible();
    await close();
    await click("添加见证人");await dialog.getByLabel("称呼",{exact:false}).fill("阿岚");
    await dialog.locator('input[type=email]').fill("witness@example.invalid");
    await dialog.locator("summary").click();await click("换一个",dialog);
    await req("POST",/\/witnesses$/,()=>click("添加见证人",dialog));
    await downloaded(/下载.*核实函/,"witness.pdf",dialog);await click(/我已保存/,dialog);
    await page.locator("summary").filter({hasText:"何时通知"}).click();
    await layout("witnesses",390,844);
    await link("此刻").click();
    await link("写一封信").click();
    await expect(button("小满",dialog)).toHaveAttribute("aria-pressed","false");
    await click("取消",dialog);
    await expect(dialog).toHaveCount(0);
    await link("托付").click();
    await link("去写一封").click();
    await expect(button("小满",dialog)).toHaveAttribute("aria-pressed","true");
    await expect(button("给小满，更改封存对象",dialog)).toBeVisible();
    if(!smtp) await verifyLetterTrial({page,button,click,dialog,layout,phase});
    await dialog.getByLabel(/^标题/).fill("老照片");
    await dialog.getByLabel(/^正文/).fill("仅作本机验收，书架第二层。");
    await dialog.getByLabel(/^标题/).press("Enter");
    await expect(dialog.getByLabel(/^正文/)).toBeFocused();
    if(smtp) await req("POST",/\/vault\/items$/,()=>click("加密保存",dialog));
    else await loseSavedReply(page,dialog,"**/api/v1/vault/items","POST",()=>click("加密保存",dialog));
    await expect(dialog).toHaveCount(0);
    if(!smtp){
      const list=page.getByRole("list",{name:"私密内容"});
      const pending=button("为小满保存纸卡",list);
      const letter=button(/^阅读「老照片」，书信，已指定小满，.+$/,list);
      const acknowledgements=()=>evidence.requests.filter(([verb,route])=>verb==="PATCH"&&/\/recipients\//.test(route)).length;
      await expect(pending).toBeVisible();
      await layout("vault-card-pending",320,568,false);
      const afterSave = page.locator("[data-toast-region] [role=status]").last();
      if (await afterSave.isVisible()) {
        const note = await afterSave.boundingBox();
        const actions = await page.getByRole("group",{name:"新增私密内容"}).boundingBox();
        if (note) expect(note.y + note.height).toBeLessThanOrEqual(actions.y);
      }
      await pending.click();
      await expect(button("下载 PDF",dialog)).toBeVisible();
      // Only compare the result in assertions so failure logs cannot print keys.
      expect(JSON.stringify(await dialog.locator("code").allTextContents())===JSON.stringify(code)).toBe(true);
      await close();
      await expect(pending).toBeFocused();
      expect(acknowledgements()).toBe(0);
      await pending.click();
      await expect(button("我已保存或打印",dialog)).toBeVisible();
      await req("PATCH",/\/recipients\//,()=>click("我已保存或打印",dialog),[200]);
      await expect(dialog).toHaveCount(0);
      await expect(pending).toHaveCount(0);
      await expect(letter).toBeFocused();
      await link("托付").click();
      await expect(text("纸卡已导出")).toBeVisible();
      await click("查看纸卡");
      await expect(button("下载 PDF",dialog)).toBeVisible();
      expect(JSON.stringify(await dialog.locator("code").allTextContents())===JSON.stringify(code)).toBe(true);
      await close();
      expect(acknowledgements()).toBe(1);
      await link("信匣").click();
      phase("pending paper card, cancellation, one explicit acknowledgement and unchanged card");
    }
    await verifyVaultShelf({page,button,click,dialog,close,layout,req,phase});
    await click("信匣管理");
    await expect(dialog).toHaveAccessibleName("信匣管理");
    await click("加密与交接",dialog);
    await expect(dialog.getByText(/标题和分类未加密/)).toBeVisible();
    await close();
    await click("信匣管理");
    await click("导出应急归档",dialog);
    await expect(dialog).toHaveAccessibleName("导出应急归档");
    const backup=await downloaded("下载归档","archive.json",dialog);
    await expect(dialog).toHaveCount(0);
    expect(fs.readFileSync(backup,"utf8").includes("仅作本机验收")).toBe(false);
    phase("witness, recipient, selected addressee, encrypted letter and archive");
    if(!smtp) await verifyPublicDraft({page,link,button,click,dialog,req,phase,layout});
    await page.setViewportSize({width:1360,height:900});
    await link("托付").click();
    await link("去演练").click();
    await expect(button(smtp?"发送演练包":"模拟发信")).toBeVisible();
    await expect(page.locator("#drill-target")).toContainText("friend@example.invalid");
    await expect(page.locator("#drill-target")).toContainText("小满");
    if(smtp) {
      await expect(button("发送演练包")).toBeDisabled();
      await page.getByRole("checkbox",{name:/同意接收演练/}).check();
    }
    const queuedAt=performance.now();
    const run=await req("POST",/\/rehearsals$/,()=>click(smtp?"发送演练包":"模拟发信"));
    expect(run.mock).toBe(!smtp);expect(run.can_confirm).toBe(!smtp);
    let attachment;
    if(smtp) {
      expect(["PENDING","IN_FLIGHT"]).toContain(run.delivery_status);
      await expect(button("核对暗号")).toHaveCount(0);
      await expect.poll(()=>messages.length,{timeout:7000,intervals:[50,150,500]}).toBe(1);
      evidence.smtpReceiveMs=Math.round(performance.now()-queuedAt);
      await click("刷新");await expect(text("发送中").first()).toBeVisible();
      await expect(button("核对暗号")).toHaveCount(0);
      releaseReceipt();
      const parts=messages[0].split(/Content-Transfer-Encoding: base64\r\n/i);
      const block=parts.at(-1).split("\r\n\r\n").at(-1).split("\r\n--")[0].trim();
      const bytes=Buffer.from(block,"base64");expect(JSON.parse(bytes).manifest.is_drill).toBe(true);
      attachment=path.join(home,"delivered.json");fs.writeFileSync(attachment,bytes,{mode:0o600});
      await expect(button("核对暗号")).toBeVisible({timeout:21000});
      evidence.smtpUIReceiptMs=Math.round(performance.now()-queuedAt);
    } else {
      attachment=await downloaded("下载模拟包","drill.json");
      expect(messages).toHaveLength(0);
    }
    await layout("rehearsal");await layout("rehearsal",390,844);await layout("rehearsal",320,650);
    const reader=await context.newPage(),net=[];
    reader.on("request",r=>{if(/^https?:/.test(r.url()))net.push(r.method())});
    await reader.setViewportSize({width:390,height:844});
    // Keep the operating system's clipboard untouched, including in CI.
    await reader.addInitScript(reject => {
      const copied = [];
      Object.defineProperty(window, "drillCopies", { value: copied });
      Object.defineProperty(navigator, "clipboard", { value: {
        async writeText(text) {
          if (reject) throw new DOMException("Fixture permission denied", "NotAllowedError");
          copied.push(text);
        }
      }});
    }, !smtp);
    await reader.goto(pathToFileURL(offline).href);
    await expect(reader.locator("#copyDrillBtn")).toBeHidden();
    const upload=reader.waitForEvent("filechooser");await reader.locator("#dropzone").press("Enter");
    await (await upload).setFiles(attachment);
    await expect(reader.locator("#bundleText")).not.toHaveValue("");
    await reader.locator("#ownerPubInput").fill(pub);await reader.locator("#claimKeyInput").fill(key);
    await reader.locator("#decryptBtn").click();
    await expect(reader.locator("#resultSection")).toBeVisible();
    await expect(reader.locator("#drillBanner")).toBeVisible();
    const phrase=(await reader.locator("#plaintextOut").textContent()).match(/AGDRILL-[A-Za-z0-9_-]+/)[0];
    expect(phrase).toMatch(/^AGDRILL-[A-Za-z0-9_-]{32}$/);
    expect(await reader.evaluate(()=>window.drillCopies.length)).toBe(0);
    await reader.locator("#copyDrillBtn").click();
    await expect(reader.locator("#copyDrillStatus")).toContainText(smtp?"暗号已复制":"已选中暗号");
    expect(await reader.evaluate(()=> window.drillCopies)).toEqual(smtp?[phrase]:[]);
    if(!smtp) expect(await reader.evaluate(()=>window.getSelection().toString())).toBe(phrase);
    await reader.locator("#claimKeyInput").fill("");
    await expect(reader.locator("#copyDrillBtn")).toBeHidden();
    await expect(reader.locator("#copyDrillStatus")).toBeEmpty();
    await expect(reader.locator("#resultSection")).not.toBeVisible();
    await reader.locator("#clearBtn").click();await expect(reader.locator("#bundleText")).toHaveValue("");
    await expect(reader.locator("#plaintextOut")).toHaveText("");
    expect(net).toHaveLength(0);
    await reader.close();
    await click("核对暗号");await expect(dialog.getByText(/标准答案/)).toHaveCount(0);
    await expect(dialog).toContainText("friend@example.invalid");
    await expect(dialog).toContainText("小满");
    await dialog.locator("input").fill("incorrect");
    await req("POST",/\/confirm$/,()=>click("核对",dialog),[400]);
    await dialog.locator("input").fill(phrase);
    await req("POST",/\/confirm$/,()=>click("核对",dialog));
    await expect(dialog).toHaveCount(0);
    await expect(text(smtp?"暗号已核对":"模拟核对完成").first()).toBeVisible();
    const handoff=(await(await page.request.get(origin+"/api/v1/health/handoff")).json()).data;
    expect([handoff.people,handoff.assigned,handoff.cards,handoff.confirmed]).toEqual([1,1,1,smtp?1:0]);
    phase("actual "+mode+" delivery, standalone offline reader, wrong and correct code, completion");
    if(!smtp) await verifyGovernance({page,button,link,click,text,dialog,close,layout,req,phase,backup,attachment,key});
    expect(fs.readFileSync(path.join(home,"app.log"),"utf8").includes(boot)).toBe(false);
    expect(evidence.outside).toHaveLength(0);expect(evidence.errors).toHaveLength(0);
    evidence.complete=true;
  }finally{
    if(!evidence.complete){
      evidence.actions=await page.locator('button:visible,[role=tab]:visible,h1:visible,h2:visible,[role=alert]:visible').evaluateAll(els=>els.map(i=>i.textContent.trim().slice(0,36)).filter(t=>!t.includes("AG")&&t)).catch(()=>[]);
    }
    fs.writeFileSync(path.join(root,"checks.json"),JSON.stringify(evidence,null,2));
    const done=once(app,"exit");if(app.exitCode===null){app.kill("SIGINT");await Promise.race([done,pause(2500)]);}
    if(app.exitCode===null)app.kill("SIGTERM");
    releaseReceipt();receiver.close();fs.closeSync(log);
    if(process.env.AG_KEEP_FIXTURE==="1"&&evidence.complete)fs.writeFileSync(path.join(root,"fixture-path"),home,{mode:0o600});
    else fs.rmSync(home,{recursive:true,force:true});
  }
});
// Lose the response only AFTER the real local service has committed. The
// editor must reconcile through a read and close without replaying the write.
async function loseSavedReply(page,dialog,endpoint,method,submit){
  const committed=[];
  const intercept=async route=>{
    if(route.request().method()!==method)return route.continue();
    const accepted=await route.fetch();
    committed.push(accepted.status());
    await route.abort("connectionreset");
  };
  await page.route(endpoint,intercept);
  try{
    await submit();
    await expect(dialog).toHaveCount(0);
    expect(committed).toHaveLength(1);
    expect([200,201]).toContain(committed[0]);
  }finally{
    await page.unroute(endpoint,intercept);
  }
}
async function verifyLetterTrial({page,button,click,dialog,layout,phase}){
  const field=dialog.getByLabel(/^正文/);
  const title=dialog.getByLabel(/^标题/);
  const draft="小满，\n\n那天我才知道，你把小时候的照片都留下来了。";
  const traffic=[];
  const watch=r=>{
    if(new URL(r.url()).pathname.includes("/api/")&&(r.method()!=="GET"||/\/vault\//.test(r.url())))traffic.push(r.method());
  };
  page.on("request",watch);
  try{
    await page.setViewportSize({width:320,height:568});
    await title.fill("旧相册");
    await title.press("Enter");
    await expect(field).toBeFocused();
    await page.setViewportSize({width:320,height:286});
    const first=button("从哪儿写起？",dialog);
    await expect(first).toBeInViewport({ratio:0.99});
    await first.click();
    await expect(button("换一句",dialog)).toBeInViewport({ratio:0.99});
    await expect(dialog.getByText("最近哪一天，你愿意再过一遍？")).toBeInViewport({ratio:0.99});
    await field.fill("风");
    await expect(first).toHaveCount(0);
    await field.press("Backspace");
    await expect(first).toBeInViewport({ratio:0.99});
    await first.click();
    await expect(button("换一句",dialog)).toBeInViewport({ratio:0.99});
    await page.setViewportSize({width:320,height:568});
    await expect(dialog.getByText("最近哪一天，你愿意再过一遍？")).toBeVisible();
    await click("换一句",dialog);
    await expect(dialog.getByText(/翻到哪张老照片/)).toBeVisible();
    await expect(field).toHaveValue("");
    await click("试读",dialog);
    await expect(field).toBeFocused();
    await expect(dialog.getByRole("alert")).toContainText("先写几句");
    await expect(field).toHaveAttribute("aria-invalid","true");
    await expect(field).toHaveAttribute("aria-errormessage","vault-editor-error");
    await layout("empty-letter",320,568,false);
    await expect(title).toHaveValue("旧相册");
    await field.fill(draft);
    await expect(button("换一句",dialog)).toHaveCount(0);
    await field.evaluate(el=>el.setSelectionRange(6,10,"backward"));
    await click("试读",dialog);
    await expect(dialog).toHaveAccessibleName("试读");
    await expect(button("加密保存",dialog)).toHaveCount(0);
    await expect(dialog.getByRole("article")).toHaveText(draft);
    await expect(dialog.getByRole("region",{name:"本机试读"})).toContainText("小满");
    await click("大字阅读",dialog);
    await expect(button("大字阅读",dialog)).toHaveAttribute("aria-pressed","true");
    await layout("trial-large",320,568,false);
    await page.keyboard.press("Escape");
    await expect(field).toBeFocused();
    await expect(field).toHaveValue(draft);
    expect(await field.evaluate(el=>[el.selectionStart,el.selectionEnd,el.selectionDirection])).toEqual([6,10,"backward"]);
    await click("试读",dialog);
    await click("大字阅读",dialog);
    await layout("trial",390,844,false);
    const range=await dialog.getByRole("article").evaluate(el=>{
      const start=el.textContent.indexOf("小时候"), end=start+3;
      const r=document.createRange();
      r.setStart(el.firstChild,start);
      r.setEnd(el.firstChild,end);
      const selection=window.getSelection();
      selection.removeAllRanges();
      selection.addRange(r);
      return [start,end];
    });
    await click("修改选中内容",dialog);
    await expect(field).toBeFocused();
    expect(await field.evaluate(el=>[el.selectionStart,el.selectionEnd])).toEqual(range);
    await click("试读",dialog);
    await click("核对收信人",dialog);
    await expect(button("小满",dialog)).toHaveAttribute("aria-pressed","true");
    await click("给小满，回到正文",dialog);
    await expect(field).toBeFocused();
    await expect(title).toHaveValue("旧相册");
    await expect(field).toHaveValue(draft);
    expect(traffic).toEqual([]);
  }finally{
    page.off("request",watch);
  }
  phase("blank cue, private local proof, large text, preserved selection, revise and review without vault requests");
}

async function verifyPublicDraft({page,link,button,click,dialog,req,phase,layout}){
  await page.setViewportSize({width:390,height:844});
  await link("托付").click();
  await click("管理 小满");
  await link("查看已托付的 1 份内容").click();
  await expect(button(/^已指定给小满\s*·\s*1\s*份$/)).toBeVisible();
  expect(new URL(page.url()).search).toBe("");
  await click("写信");
  await expect(button("仅自己封存，更改封存对象",dialog)).toBeVisible();
  const personal = dialog.getByLabel(/^正文/);
  await personal.fill("给明年的我。");
  await click("试读",dialog);
  await expect(dialog.getByRole("region",{name:"本机试读"})).toContainText("仅自己封存");
  await expect(button("核对收信人",dialog)).toHaveCount(0);
  await layout("personal-trial",390,844,false);
  await click("选择收信人",dialog);
  await expect(button(/^仅自己封存/,dialog.getByRole("group",{name:"留给谁"}))).toHaveAttribute("aria-pressed","true");
  await expect(personal).toHaveValue("给明年的我。");
  await personal.fill("");
  await click("取消",dialog);
  await expect(dialog).toHaveCount(0);
  await link("公开遗言").click();
  await click("写第一篇");
  const timing=dialog.getByRole("combobox",{name:"公开时机"});
  await expect(timing).toHaveValue("DRAFT");
  const title=dialog.getByRole("textbox",{name:/^标题/});
  const body=dialog.locator("#public-legacy-markdown");
  await title.fill("小院");
  await click("预览效果",dialog);
  await click("保存草稿",dialog);
  await expect(body).toBeFocused();
  const draft="桂花树旁那盆薄荷，喜欢的人可以剪几枝带走。";
  await body.fill(draft);
  await title.press("Enter");
  await expect(body).toBeFocused();
  await title.fill("信".repeat(67));
  await click("保存草稿",dialog);
  await expect(title).toBeFocused();
  await expect(dialog.getByRole("alert")).toContainText("标题过长");
  await title.fill("小院");
  await page.goBack();
  const leave=page.getByRole("dialog",{name:"放弃未保存的修改？"});
  await click("继续编辑",leave);
  await expect(leave).toHaveCount(0);
  await expect(body).toHaveValue(draft);
  await expect(timing).toHaveValue("DRAFT");
  await body.focus();
  await body.press("End");
  await body.press("Shift+ArrowLeft");
  const caret=()=>body.evaluate(el=>[el.selectionStart,el.selectionEnd,el.selectionDirection]);
  const selected=await caret();
  expect(selected[1]-selected[0]).toBe(1);
  await click("预览效果",dialog);
  await click("写正文",dialog);
  await expect(body).toBeFocused();
  expect(await caret()).toEqual(selected);
  await click("预览效果",dialog);
  await expect(dialog.getByText(draft)).toBeVisible();
  await layout("public-preview",320,568,false);
  const saved=await req("POST",/\/public-posts$/,()=>click("保存草稿",dialog));
  expect(saved.status).toBe("DRAFT");
  expect(saved.publish_on_release).toBe(false);
  await expect(dialog).toHaveCount(0);
  const article=page.getByRole("article").filter({hasText:"小院"});
  await click("继续写",article);
  await expect(body).toHaveValue(draft);
  await expect(timing).toHaveValue("DRAFT");
  await timing.selectOption("SCHEDULED");
  await expect(button("保存，触发后公开",dialog)).toBeVisible();
  await click("取消",dialog);
  await click("放弃并关闭",dialog);
  await expect(dialog).toHaveCount(0);
  await expect(article.getByText("草稿",{exact:true})).toBeVisible();
  await click("继续写",article);
  const amended=draft+"下雨的日子，记得把盆搬到廊下。";
  await body.fill(amended);
  await loseSavedReply(page,dialog,"**/api/v1/public-posts/*","PUT",()=>click("保存草稿",dialog));
  await expect(article.getByText(amended)).toBeVisible();
  await expect(article.getByText("草稿",{exact:true})).toBeVisible();
  await expect(article).toHaveCount(1);
  phase("private create and public draft update reconcile a lost reply without a second write");
  phase("recipient filter does not affect a new letter, public draft defaults and navigation protection");
}
async function verifyVaultShelf({page,button,click,dialog,close,layout,req,phase}){
  const list=page.getByRole("list",{name:"私密内容"});
  const letter=button(/^阅读「老照片」，书信，已指定小满，.+$/,list);
  const starters=page.getByRole("group",{name:"新增私密内容"});
  const searchBar=page.getByRole("search");
  const search=searchBar.getByRole("textbox",{name:"搜索标题或条目 ID"});
  const filter=button("筛选",searchBar);
  await expect(letter).toBeVisible();
  await expect(list.getByRole("listitem")).toHaveCount(1);
  await layout("vault",1360,900);
  await click("信匣管理");
  await expect(dialog).toHaveAccessibleName("信匣管理");
  await expect(button("导出应急归档",dialog)).toBeVisible();
  await expect(button("加密与交接",dialog)).toBeVisible();
  await close();
  const rail=page.locator('aside[aria-label="信匣分区"]');
  await click("加密与交接",rail);
  await expect(dialog).toHaveAccessibleName("加密与交接");
  await expect(dialog).toContainText("标题和分类未加密");
  await close();
  await click("导出应急归档",rail);
  await expect(dialog).toHaveAccessibleName("导出应急归档");
  await expect(button("下载归档",dialog)).toBeEnabled();
  await click("取消",dialog);
  await expect(dialog).toHaveCount(0);
  for(const [w,h] of [[320,568],[390,844]]){
    await layout("vault",w,h,false);
    await expect(button("信匣管理")).toBeVisible();
    await expect(button("导出应急归档")).toBeHidden();
    for(const [label,category,format] of [
      ["写信","letter","文字"],["建清单","asset_finance","清单"],["加附件","attachment_bundle","附件"],
    ]){
      const start=button(label,starters);
      await expect(start).toBeInViewport();
      await start.click();
      await expect(dialog.getByRole("combobox",{name:"分类",exact:true})).toHaveValue(category);
      await expect(button(format,dialog.getByRole("group",{name:"内容形式"}))).toHaveAttribute("aria-pressed","true");
      await expect(button(/^仅自己封存/,dialog.getByRole("group",{name:"留给谁"}))).toHaveAttribute("aria-pressed","true");
      await expect(button("小满",dialog)).toHaveCount(0);
      await click(/^指定亲友或本机伴侣/,dialog);
      await expect(button("小满",dialog)).toHaveAttribute("aria-pressed","false");
      await click(/^仅自己封存/,dialog.getByRole("group",{name:"留给谁"}));
      await click("取消",dialog);
      await expect(dialog).toHaveCount(0);
      await expect(list.getByRole("listitem")).toHaveCount(1);
    }
  }
  phase("desktop archive and mobile letter, checklist and attachment entry and cancellation");

  await search.fill("照片");
  await expect(letter).toBeVisible();
  await req("GET",/\/vault\/items\/[^/]+$/,()=>letter.click(),[200]);
  await expect(dialog.getByText(/书架第二层/)).toBeVisible();
  await click("合上",dialog);
  await expect(dialog).toHaveCount(0);
  await expect(letter).toBeFocused();
  await expect(search).toHaveValue("照片");

  const type=button(/^书信\s*1\s*份$/,dialog.getByRole("group",{name:"分类",exact:true}));
  const people=dialog.getByRole("group",{name:"接收人",exact:true});
  const recipient=button(/^小满\s*1\s*份$/,people);
  const summary=button(/^书信\s*·\s*已指定给小满\s*·\s*1\s*份$/);
  const checkSelection=async selected=>{
    await expect(type).toHaveAttribute("aria-pressed",String(selected));
    await expect(recipient).toHaveAttribute("aria-pressed",String(selected));
  };
  // Exercise the icon and the opposite check area, not only the text label.
  const pressRow=async(row,right)=>{
    const {width,height,groupWidth}=await row.evaluate(el=>({
      width:el.clientWidth,height:el.clientHeight,groupWidth:el.parentElement.clientWidth,
    }));
    expect(height).toBeGreaterThanOrEqual(44);
    expect(width).toBeGreaterThanOrEqual(groupWidth-1);
    await row.click({position:{x:right?width-8:8,y:height/2}});
  };
  await filter.click();
  await expect(dialog).toHaveAccessibleName("筛选");
  await checkSelection(false);
  await expect(button(/^仅自己\s*0\s*份$/,people)).toBeDisabled();
  await pressRow(type,false);
  await pressRow(recipient,true);
  await checkSelection(true);
  await layout("vault-filter",320,568,false);
  await click("查看 1 份内容",dialog);
  await expect(dialog).toHaveCount(0);
  await expect(summary).toBeVisible();
  await expect(letter).toBeVisible();
  await summary.click();
  await checkSelection(true);
  await click("重置",dialog);
  await checkSelection(false);
  await click("关闭",dialog);
  await expect(dialog).toHaveCount(0);
  await expect(summary).toBeFocused();
  await summary.click();
  await click("重置",dialog);
  await click("查看 1 份内容",dialog);
  await expect(summary).toHaveCount(0);
  await expect(filter).toBeFocused();
  await filter.click();
  await checkSelection(false);
  await pressRow(type,true);
  await pressRow(recipient,false);
  await click("查看 1 份内容",dialog);
  await filter.click();
  await checkSelection(true);
  await close();
  await click("清除筛选");
  await expect(summary).toHaveCount(0);
  await expect(filter).toBeFocused();
  await expect(search).toHaveValue("照片");
  await search.fill("不存在的标题");
  await expect(letter).toHaveCount(0);
  await expect(list.getByRole("heading",{name:"没有匹配的内容"})).toBeVisible();
  await filter.click();
  await expect(button("暂无匹配内容",dialog)).toBeDisabled();
  await close();
  await click("清空搜索",searchBar);
  await expect(search).toBeFocused();
  await expect(search).toHaveValue("");
  await expect(letter).toBeVisible();
  await page.setViewportSize({width:390,height:844});
  phase("whole-row reading, retained search, full-row filters, dismissed reset, clear and no results");
}

async function verifyGovernance({page,button,link,click,text,dialog,close,layout,req,phase,backup,attachment,key}){
  await page.setViewportSize({width:1360,height:900});
  const tab=async(name)=>page.getByRole("tab",{name,exact:true}).click();
  await tab("待办清单");
  const panel=page.locator("#gov-panel-checklist");
  await panel.locator("select").first().selectOption("IN_PROGRESS");
  await panel.locator("textarea,input").first().fill("本地演练");
  await req("PUT",/\/checklist\/official\//,()=>button("保存",panel).first().click());
  await layout("checklist");
  await tab("系统体检");await click(/开始体检|立即体检/);
  await expect(button("立即体检")).toBeVisible();
  await page.locator("summary").filter({hasText:"域名与服务器续费"}).click();
  await page.getByLabel("自有域名").fill("example.invalid");
  await page.getByLabel("域名到期日").fill("2030-12-20");
  await page.getByLabel("服务器到期日").fill("2030-11-10");
  await click("保存并复查");await expect(button("保存并复查")).toBeEnabled();
  await layout("health");await layout("health",390,844);
  await page.getByLabel("切换体检分区").selectOption("anchors");
  await expect(button("添加节点")).toBeVisible();
  await click("添加节点");await close();
  await page.locator("summary").filter({hasText:"离线与部署工具"}).click();
  await click("边缘节点模板");await expect(dialog).toBeVisible();await close();
  await click("校验备份");
  await dialog.locator("input[type=file]").setInputFiles(backup);
  await expect(dialog.getByText(/验真通过|校验通过/).first()).toBeVisible();
  await dialog.locator("input[type=file]").setInputFiles(attachment);
  await expect(dialog.getByText(/验真通过|校验通过/).first()).toBeVisible();
  await close();
  await click("拆分或还原纸卡");await dialog.locator("input").first().fill(key);
  await click("生成分片",dialog);
  const shares=await dialog.locator(".paper-card code,.paper-card pre").allTextContents();
  expect(shares.length).toBeGreaterThanOrEqual(3);
  await click("还原",dialog);await dialog.locator("textarea").fill(shares.slice(0,2).join("\n"));await click("还原密钥",dialog);
  await expect(dialog.getByText(/已还原，与原密钥一致/).first()).toBeVisible();
  await close();await page.setViewportSize({width:1360,height:900});
  await tab("操作日志");await click("完整复核");await expect(button("完整复核")).toBeEnabled();
  await page.locator("#gov-panel-audit summary").first().click();await layout("audit",1360,900,false);
  await tab("发件记录"); await click("刷新");await expect(page.locator('#gov-panel-outbox table').getByText("模拟邮箱",{exact:true}).first()).toBeVisible();
  await layout("outbox",390,844);await layout("outbox",1360,900);
  phase("checklist, health, renewal, backup reader, split and recovery, audit and outbox");
  await link("此刻").click();await click("校验备份");await close();
  await click("账户与更多");await page.getByRole("menuitem",{name:/快速跳转/}).click();
  await page.getByLabel("搜索快捷操作").fill("演练");await page.keyboard.press("Enter");
  await expect(page.locator("#gov-panel-rehearsals")).toBeVisible();
  await link("托付").click();await click("管理 小满");await click("移除 小满",dialog);
  await expect(dialog.getByText(/专属内容/)).toBeVisible();await close();
  await click("管理 小满");await click("移除 小满",dialog);await click("确认移除并保留原件",dialog);await expect(dialog).toHaveCount(0);
  await link("信匣").click();
  const originals=page.getByRole("list",{name:"私密内容"});
  const original=button(/^阅读「老照片」，书信，仅自己，.+$/,originals);
  await expect(text("仅自己",originals)).toBeVisible();
  await expect(original).toBeVisible();
  // Request, display and immediately dismiss a fresh preview each time.
  for (let n=0; n<6; n++){
    await req("GET",/\/vault\/items\/[^/]+$/,()=>original.click(),[200]);
    await expect(dialog.getByText(/书架第二层/)).toBeVisible();
    await close();
    await expect(original).toBeFocused();
  }
  await click("账户与更多");await page.getByRole("menuitem",{name:/退出登录/}).click();
  await expect(page.locator("#login-email")).toBeVisible();
  await layout("login");await layout("login",390,844);
  phase("quick switch, recipient removal keeps owner original, signed out");
}
