#!/usr/bin/env python3
"""Owned real-process fixtures. No shared services or Pis are modified."""
import os,sys,pathlib,tempfile,subprocess,json,time,uuid,socket,urllib.request,urllib.error,signal,fcntl,http.server,http.client,threading,shutil
import host_runs
ROOT=pathlib.Path.cwd(); S=ROOT/'agent_work/adversarial/sol'; E=S/'evidence'
def port():
 with socket.socket() as s:s.bind(('127.0.0.1',0));return s.getsockname()[1]
def wait(fn,seconds=30,label='condition'):
 end=time.monotonic()+seconds
 while time.monotonic()<end:
  v=fn()
  if v:return v
  time.sleep(.05)
 raise AssertionError('deadline/missed barrier: '+label)
def request(url,method='GET',data=None,token=None):
 headers={}
 if data is not None:headers['Content-Type']='application/json';data=json.dumps(data).encode()
 if token:headers['Authorization']='Bearer '+token
 req=urllib.request.Request(url,method=method,data=data,headers=headers)
 try:
  with urllib.request.urlopen(req,timeout=15) as r:return r.status,dict(r.headers),r.read()
 except urllib.error.HTTPError as e:return e.code,dict(e.headers),e.read()
class Cluster:
 def __init__(self,name,extra=None,proxy=None):
  self.w=pathlib.Path(tempfile.mkdtemp(prefix='flamethrower-sol-'+name+'-'));self.id='sol_'+uuid.uuid4().hex[:12];self.procs={};self.files=[];self.units=[]
  self.env=dict(os.environ,FLAME_PG_SCHEMA=self.id,FLAME_S3_PREFIX=self.id,FLAME_LISTEN='127.0.0.1:'+str(port()),FLAME_API_TOKEN=uuid.uuid4().hex,FLAME_JOIN_TOKEN=uuid.uuid4().hex,FLAME_METRICS_LISTEN='127.0.0.1:'+str(port()))
  self.env['FLAME_URL']='http://'+self.env['FLAME_LISTEN']
  if extra:self.env.update(extra)
  if proxy:self.env['FLAME_S3_ADVERTISED_ENDPOINT']=proxy
  self.url=self.env['FLAME_URL'];self.token=self.env['FLAME_API_TOKEN'];self.join=self.env['FLAME_JOIN_TOKEN']
  self.cli_bin=ROOT/'bin/flame'
 def start(self):
  self.cmd([str(ROOT/'bin/flamed'),'migrate']);self.spawn('flamed',[str(ROOT/'bin/flamed'),'serve'])
  wait(lambda:self.health(),20,'flamed ready');self.cli('image','push','sol:x86','images/out/x86_64')
  return self
 def health(self):
  try:return request(self.url+'/v1/healthz')[0]==200
  except Exception:return False
 def cmd(self,args,env=None,check=True,timeout=120):
  p=subprocess.run(args,cwd=ROOT,env=env or self.env,capture_output=True,timeout=timeout)
  if check and p.returncode:raise AssertionError((args,p.returncode,p.stdout.decode(errors='replace'),p.stderr.decode(errors='replace')))
  return p
 def cli(self,*args,check=True):return self.cmd([str(self.cli_bin),*args],check=check)
 def api(self,path,method='GET',data=None,agent=False):return request(self.url+path,method,data,self.join if agent else self.token)
 def sql(self,query):
  p=self.cmd(['psql',self.env['FLAME_PG_URL'],'-XqAt','-c',f'SET search_path={self.id}; {query}']);return p.stdout.decode().strip()
 def job(self,j):
  st,h,b=self.api('/v1/jobs/'+j);assert st==200,(st,b);return json.loads(b)
 def submit(self,command='echo fixture > out/x',arch=None,image='sol:x86',**kwargs):
  j=uuid.uuid4().hex;body={'image':image,'command':['sh','-c',command],**kwargs}
  if arch:body['arch']=arch
  st,h,b=self.api('/v1/jobs/'+j,'PUT',body)
  return j,st,json.loads(b)
 def success(self,j,seconds=90):
  job=wait(lambda:(x if (x:=self.job(j))['state'] in ['SUCCEEDED','FAILED','CANCELLED'] else None),seconds,'terminal '+j)
  assert job['state']=='SUCCEEDED',job
  dest=self.w/('result-'+j);self.cli('job','result',j,'--extract',str(dest));return dest
 def spawn(self,name,args,env=None):
  log=open(self.w/(name+'.log'),'wb');self.files.append(log)
  p=subprocess.Popen(args,cwd=ROOT,env=env or self.env,stdout=log,stderr=subprocess.STDOUT);self.procs[name]=p;(self.w/(name+'.pid')).write_text(str(p.pid));return p
 def agent(self,name,flags=(),service=False,envextra=None,binary=None):
  env=dict(self.env,FLAME_STATE_DIR=str(self.w/'state'/name),FLAME_NODE_NAME=self.id+'-'+name,**(envextra or {}))
  args=[str(binary or ROOT/'bin/flame-agent'),'--vcpus','1','--mem-mib','512',*flags]
  if not service:return self.spawn(name,args,env)
  unit='flame-sol-'+self.id+'-'+name;self.units.append(unit)
  command=['systemd-run','--quiet','--unit',unit,'-p','Delegate=yes','-p','WorkingDirectory='+str(ROOT),'-p','StandardOutput=append:'+str(self.w/(name+'.log')),'-p','StandardError=append:'+str(self.w/(name+'.log'))]
  for k in ['FLAME_URL','FLAME_JOIN_TOKEN','FLAME_STATE_DIR','FLAME_NODE_NAME']:
   command+=['--setenv='+k+'='+env[k]]
  self.cmd(command+args+['--cgroup-root','self'])
  pid=int(wait(lambda:self.cmd(['systemctl','show','-p','MainPID','--value',unit]).stdout.decode().strip(),10));assert pid>0
  (self.w/(name+'.pid')).write_text(str(pid));self.procs[name]=pid;return pid
 def pid(self,name):return int((self.w/(name+'.pid')).read_text())
 def stop(self,name,sig=signal.SIGTERM):
  if name not in self.procs:return
  p=self.procs[name];pid=self.pid(name)
  if isinstance(p,subprocess.Popen) and p.poll() is not None:return
  proc=pathlib.Path(f'/proc/{pid}')
  if proc.exists():
   assert (proc/'cwd').resolve()==ROOT,('refuse signal wrong cwd',pid)
   assert (proc/'exe').resolve().name in ['flame-agent','flamed','flame','capture-agent'],('refuse signal exe',pid)
   unrelated=host_runs.snapshot()
   print('signal owned PID',pid,sig,'cwd',ROOT,flush=True);os.kill(pid,sig)
   if isinstance(p,subprocess.Popen):p.wait(timeout=40)
   else:wait(lambda:not proc.exists(),40,'service departure')
   host_runs.verify(unrelated)
 def close(self):
  for name in reversed(list(self.procs)):self.stop(name)
  for f in self.files:f.close()
  print('fixture',self.w,'schema/prefix',self.id,flush=True)
  # Keep owned evidence and directories for inspection; no shared state cleanup.
 def __enter__(self):return self.start()
 def __exit__(self,*args):self.close()
def cgroup_pids(cg):
 out=[]
 for f in cg.glob('**/cgroup.procs'):
  for n in f.read_text().split():out.append(int(n))
 return out

class Proxy:
 def __init__(self,upstream=38333):
  self.block_get=False;self.stall_get=False;self.get_arrived=threading.Event();self.get_release=threading.Event();self.hold_log=None;self.drop_path=None;self.drop_done=False;self.arrived=threading.Event();self.release=threading.Event();self.events=[];self.outcomes={};self.mu=threading.Lock();outer=self
  class Handler(http.server.BaseHTTPRequestHandler):
   def log_message(self,*args):pass
   def do_GET(self):self.forward()
   def do_PUT(self):self.forward()
   def do_HEAD(self):self.forward()
   def do_POST(self):self.forward()
   def do_DELETE(self):self.forward()
   def forward(self):
    path=self.path.split('?')[0]
    data=self.rfile.read(int(self.headers.get('Content-Length','0')))
    if outer.stall_get and self.command=='GET':
     outer.get_arrived.set()
     if not outer.get_release.wait(20):raise TimeoutError('stalled GET barrier deadline')
    if outer.block_get and self.command=='GET':
     with outer.mu:outer.events.append({'method':'GET','path':path,'status':503,'blocked':True,'observed_at':time.monotonic()})
     self.send_response(503);self.send_header('Content-Length','0');self.end_headers();return
    conn=http.client.HTTPConnection('127.0.0.1',upstream,timeout=20)
    headers={k:v for k,v in self.headers.items() if k.lower() not in ['connection','transfer-encoding']}
    try:
     conn.request(self.command,self.path,body=data,headers=headers);r=conn.getresponse();body=r.read();status=r.status;rh=r.getheaders()
     if self.command=='PUT' and path.endswith('/outcome.json') and status==200:outer.outcomes[path.split('/')[-2]]=json.loads(data)
     event={'method':self.command,'path':path,'status':status,'persisted_at':time.monotonic(),'persisted_walltime':time.time()}
     if data and self.headers.get('Content-Type','').startswith('application/json'):
      try:
       parsed=json.loads(data)
       if 'free' in parsed:event['free']=parsed['free'];event['seq']=parsed.get('seq')
      except ValueError:pass
     with outer.mu:outer.events.append(event)
     if outer.drop_path==path and not outer.drop_done:
      outer.drop_done=True;self.connection.shutdown(socket.SHUT_RDWR);self.connection.close();return
     hold=outer.hold_log and self.command=='PUT' and path.endswith(outer.hold_log) and not outer.arrived.is_set()
     if hold:
      outer.arrived.set()
      if not outer.release.wait(20):raise TimeoutError('fixture log barrier deadline')
      # The durable PUT landed but its reply is lost. The final upload must retry it.
      self.connection.shutdown(socket.SHUT_RDWR);self.connection.close();return
     self.send_response(status)
     for k,v in rh:
      if k.lower() not in ['transfer-encoding','connection','content-length']:self.send_header(k,v)
     self.send_header('Content-Length',dict(rh).get('Content-Length',str(len(body))) if self.command=='HEAD' else str(len(body)));self.end_headers()
     if self.command!='HEAD':self.wfile.write(body)
    except (BrokenPipeError,ConnectionResetError):pass
    finally:conn.close()
  self.server=http.server.ThreadingHTTPServer(('127.0.0.1',0),Handler);self.server.daemon_threads=True
  self.url='http://127.0.0.1:'+str(self.server.server_port)
  self.thread=threading.Thread(target=self.server.serve_forever,daemon=True);self.thread.start()
 def close(self):self.release.set();self.get_release.set();self.server.shutdown();self.server.server_close();self.thread.join()
 def __enter__(self):return self
 def __exit__(self,*args):self.close()

def left_down():
 with Cluster('leftdown') as c:
  j,st,_=c.submit('sleep 15; echo survived-retry > out/x');assert st==200
  a=c.agent('dead')
  cg=pathlib.Path('/sys/fs/cgroup/flamethrower/agent-'+c.id+'-dead')
  def vm():
   for pid in cgroup_pids(cg):
    try:
     if pathlib.Path(f'/proc/{pid}/comm').read_text().strip()=='firecracker':return pid
    except FileNotFoundError:pass
  vpid=wait(vm,40,'VMM creation')
  arow=c.sql(f"select attempt_id||' '||command_started from attempts where job_id='{j}'")
  assert arow.endswith(' false') or arow.endswith(' f'),'missed pre-started-heartbeat barrier '+arow
  before=[str(p.relative_to(c.w)) for p in (c.w/'state/dead/attempts').rglob('*')]
  assert before,'no attempt directory'
  print('VMM',vpid,'DB pre-start',arow,'attempt inventory',before,flush=True)
  c.stop('dead',signal.SIGKILL)
  after_kill=c.sql(f"select command_started from attempts where attempt_id='{arow.split()[0]}'");assert after_kill in ['f','false'],'invalid trial: started heartbeat committed before termination'
  wait(lambda:not pathlib.Path(f'/proc/{vpid}').exists(),5,'VMM dies after parent')
  wait(lambda:not cgroup_pids(cg),5,'attempt cgroup empty')
  # Process-only registration is a real control-plane client; it cannot receive a VM job.
  nid,sid=uuid.uuid4().hex,uuid.uuid4().hex
  st,_,b=c.api(f'/v1/nodes/{nid}/sessions/{sid}','PUT',{'name':'process-only','arch':'amd64','capabilities':[],'fc_version':'','capacity':{'vcpus':1,'mem_mib':512,'disk_mib':8192}},agent=True);assert st==200,(st,b)
  st,_,b=c.api(f'/v1/sessions/{sid}/claims/{uuid.uuid4().hex}','PUT',{'free':{'vcpus':1,'mem_mib':512,'disk_mib':8192}},agent=True);assert st==200,(st,b)
  assert c.sql(f"select count(*) from attempts where node_id='{nid}'")=='0'
  c.agent('survivor');out=c.success(j,90);assert(out/'x').read_bytes()==b'survived-retry\n'
  after=[str(p.relative_to(c.w)) for p in (c.w/'state/dead/attempts').rglob('*')]
  cgleft=[str(p) for p in cg.glob('attempt-*')]
  record={'job':j,'attempt':arow.split()[0],'pre_started_heartbeat':arow,'command_started_after_kill':after_kill,'vmm_gone':not pathlib.Path(f'/proc/{vpid}').exists(),'cgroup_empty':not cgroup_pids(cg),'before':before,'while_left_down':after,'left_cgroups':cgleft,'process_only_grants':0}
  (E/'left-down-first.json').write_text(json.dumps(record,indent=2));print(json.dumps(record),flush=True)
  c.agent('dead');wait(lambda:not list((c.w/'state/dead/attempts').glob('*')),15,'restart removes directories')
  record['after_restart']=list(str(p) for p in (c.w/'state/dead/attempts').glob('*'))
  (E/'left-down.json').write_text(json.dumps(record,indent=2));(E/('left-down-'+c.id+'.json')).write_text(json.dumps(record,indent=2))
  if after or cgleft:
   print('OBSERVED CONTRACT BREAK: left-down node retains attempt directory/cgroup; restart cleans',flush=True)
   raise AssertionError('SOL-1: left-down directory/cgroup cleanup oracle violated')

def placement():
 with Cluster('placement') as c:
  jobs=[]
  for arch in ['amd64','any']:
   j,st,b=c.submit('sleep 3; uname -m > out/arch',arch=arch);assert st==200,(st,b);jobs.append(j)
  bad,st,b=c.submit(arch='arm64');assert st==400,(st,b)
  assert c.sql(f"select count(*) from jobs where job_id='{bad}'")=='0'
  assert bad not in c.cli('debug','bucket-ls','jobs/').stdout.decode()
  time.sleep(1)
  for j in jobs:assert c.job(j)['state']=='PENDING' and not c.job(j).get('attempts'),c.job(j)
  pid=c.agent('svc',service=True)
  unit=c.units[-1];cg=c.cmd(['systemctl','show','-p','ControlGroup','--value',unit]).stdout.decode().strip()
  assert c.cmd(['systemctl','show','-p','Delegate','--value',unit]).stdout.strip()==b'yes'
  assert '0::'+cg in pathlib.Path(f'/proc/{pid}/cgroup').read_text()
  unitcg=pathlib.Path('/sys/fs/cgroup'+cg);assert unitcg.is_dir()
  def unitvm():
   for child in cgroup_pids(unitcg):
    try:
     if pathlib.Path(f'/proc/{child}/comm').read_text().strip()=='firecracker':return child
    except FileNotFoundError:pass
  vpid=wait(unitvm,30,'delegated service VMM');assert cg+'/' in pathlib.Path(f'/proc/{vpid}/cgroup').read_text()
  image=json.loads((ROOT/'images/out/x86_64/image.json').read_text())
  for j in jobs:
   out=c.success(j);assert(out/'arch').read_bytes()==b'x86_64\n';job=c.job(j)
   spec=job['spec'];assert spec['image']['archs']['amd64']['kernel']=='sha256:'+image['kernel_sha256'],spec
   assert spec['image']['archs']['amd64']['rootfs']=='sha256:'+image['rootfs_sha256'],spec
  # Declare ARM without executing it: reuse the manifest's immutable blobs in this placement-only fixture.
  st,_,b=c.api('/v1/images/sol/tags/x86');assert st==200,(st,b)
  manifest=json.loads(b)
  print('image API',manifest,flush=True)
  if 'manifest' in manifest:manifest=manifest['manifest']
  archimg=manifest['archs']['amd64']
  st,_,b=c.api('/v1/images/sol/tags/multi','PUT',{'init_contract':1,'archs':{'amd64':archimg,'arm64':archimg}});assert st==200,(st,b)
  j,st,b=c.submit(arch='arm64',image='sol:multi');assert st==200,(st,b)
  x86,st,b=c.submit('echo eligible > out/x',arch='amd64');assert st==200,(st,b)
  out=c.success(x86);assert(out/'x').read_bytes()==b'eligible\n'
  job=c.job(j);assert job['state']=='PENDING' and job['wait_reason']=='no_eligible_node' and not job.get('attempts'),job
  c.cli('job','cancel',j)
  (E/'placement.json').write_text(json.dumps({'jobs':[c.job(x) for x in jobs],'impossible':bad,'arm_pending':job,'eligible_while_arm_pending':c.job(x86),'service_unit':unit,'agent_pid':pid,'vmm_pid':vpid,'delegated_cgroup':cg},indent=2))
  print('placement PASS jobs',jobs,'impossible',bad,'ARM pending',j,'service',unit,'pid',pid,'cgroup',cg,flush=True)

def endpoints():
 with Proxy() as proxy:
  with Cluster('endpoints',proxy=proxy.url) as c:
   proxy.block_get=True
   j,st,b=c.submit('echo restored > out/x',max_attempts=2);assert st==200,(st,b)
   pid=c.agent('svc',service=True)
   first=wait(lambda:(x if (x:=c.job(j)).get('attempts') else None),30,'claim with endpoint down')
   attempt=first['attempts'][0];before=c.sql("select last_seq from nodes where name='"+c.id+"-svc'")
   time.sleep(5)
   during=c.job(j);after=c.sql("select last_seq from nodes where name='"+c.id+"-svc'")
   assert int(after)>int(before),(before,after)
   assert during['attempts'][0]['deadline_at']==attempt['deadline_at'],during
   assert c.procs['svc']==pid and pathlib.Path(f'/proc/{pid}').exists()
   proxy.block_get=False
   prior=c.job(j);assert prior['state'] in ['PENDING','RUNNING','FAILED','SUCCEEDED'],prior
   fresh,st,b=c.submit('echo fresh > out/x');assert st==200,(st,b)
   out=c.success(fresh);assert(out/'x').read_bytes()==b'fresh\n'
   evidence={'first':first,'during':during,'heartbeat_seq_before':before,'heartbeat_seq_after':after,'fresh':c.job(fresh),'prior_after_restore':prior,'x86_only':True,'outage_behavior':'503 failed two stages immediately as stage_timeout; established node kept heartbeating'}
   (E/'endpoints.json').write_text(json.dumps(evidence,indent=2))
   print('advertised endpoint outage PASS; heartbeat',before,'->',after,'deadline stable',attempt['deadline_at'],'restored and fresh outputs correct',flush=True)

 with Proxy() as proxy:
  with Cluster('endpoint-stall',proxy=proxy.url) as c:
   proxy.stall_get=True
   j,st,b=c.submit('echo unblocked > out/x',max_attempts=2);assert st==200,(st,b)
   pid=c.agent('svc',service=True)
   assert proxy.get_arrived.wait(30),'missed real blob GET barrier'
   first=c.job(j);attempt=first['attempts'][0];assert attempt['state']=='LEASED',first
   before=int(c.sql("select last_seq from nodes where name='"+c.id+"-svc'"));time.sleep(5)
   during=c.job(j);after=int(c.sql("select last_seq from nodes where name='"+c.id+"-svc'"))
   assert after>before and len(during['attempts'])==1 and during['attempts'][0]['state']=='LEASED',during
   assert during['attempts'][0]['deadline_at']==attempt['deadline_at']
   proxy.get_release.set();out=c.success(j);assert(out/'x').read_bytes()==b'unblocked\n'
   fresh,st,b=c.submit('echo fresh-after-stall > out/x');assert st==200,(st,b);out=c.success(fresh);assert(out/'x').read_bytes()==b'fresh-after-stall\n'
   (E/'endpoints-stalled.json').write_text(json.dumps({'before':first,'during_stall':during,'seq_before':before,'seq_after':after,'after_release':c.job(j),'fresh':c.job(fresh)},indent=2))
   print('stalled advertised GET PASS: live LEASED grant, heartbeat',before,'->',after,'deadline fixed, release and fresh job correct',flush=True)

def follow():
 with Proxy() as proxy:
  with Cluster('follow',proxy=proxy.url) as c:
   raw=c.w/'raw';raw.mkdir();binary=pathlib.Path(os.environ['SOL_CAPTURE_AGENT'])
   proxy.hold_log='/log/000002.log'
   c.agent('a',binary=binary,envextra={'SOL_RAW_CONSOLE':str(raw)})
   j,st,b=c.submit('i=1; while [ $i -le 12 ]; do echo SOL-line-$i; i=$((i+1)); sleep 0.4; done; echo done > out/x');assert st==200,(st,b)
   log=open(c.w/'follow.raw','wb');err=open(c.w/'follow.err','wb');c.files.extend([log,err])
   follower=subprocess.Popen([str(c.cli_bin),'job','logs','-f',j],cwd=ROOT,env=c.env,stdout=log,stderr=err)
   c.procs['follower']=follower;(c.w/'follower.pid').write_text(str(follower.pid))
   assert proxy.arrived.wait(30),'missed durable segment barrier'
   before=(c.w/'follow.raw').read_bytes();time.sleep(1.2);held=(c.w/'follow.raw').read_bytes()
   currentraw=b''.join(p.read_bytes() for p in raw.glob('*.raw'));assert currentraw.startswith(held) and held.startswith(before),'follower is not a console prefix while upload response is held'
   status_before=c.api('/v1/status');metrics_before=request('http://'+c.env['FLAME_METRICS_LISTEN']+'/metrics')
   assert status_before[0]==200 and metrics_before[0]==200
   snap_before=json.loads(status_before[2]);live_before=int(c.sql("select count(*) from attempts where state in ('LEASED','RUNNING')"))
   assert snap_before['running']==live_before==1 and snap_before['jobs']['RUNNING']==1,snap_before
   assert b'flame_attempts_running 1' in metrics_before[2] and b'flame_jobs{state="RUNNING"} 1' in metrics_before[2]
   proxy.release.set()
   c.success(j);assert follower.wait(timeout=20)==0,(c.w/'follow.err').read_bytes()
   job=c.job(j);aid=job['winner'];captured=(raw/(aid+'.raw')).read_bytes()
   final=c.cli('job','logs',j).stdout;shown=(c.w/'follow.raw').read_bytes()
   assert shown==final==captured,('console/follower/persistence mismatch',len(shown),len(final),len(captured))
   assert all(shown.splitlines().count(('SOL-line-'+str(i)).encode())==1 for i in range(1,13)),shown
   # Host loss after a segment response, before outcome. A new attempt has a separate raw capture.
   proxy.hold_log=None
   retry,st,b=c.submit('i=1; while [ $i -le 16 ]; do echo RETRY-line-$i; i=$((i+1)); sleep 0.4; done; echo retry > out/x',max_attempts=3);assert st==200,(st,b)
   retryout=open(c.w/'retry-follow.raw','wb');retryerr=open(c.w/'retry-follow.err','wb');c.files.extend([retryout,retryerr])
   rf=subprocess.Popen([str(c.cli_bin),'job','logs','-f',retry],cwd=ROOT,env=c.env,stdout=retryout,stderr=retryerr);c.procs['retry-follower']=rf;(c.w/'retry-follower.pid').write_text(str(rf.pid))
   start_events=len(proxy.events)
   published=wait(lambda:[x for x in proxy.events[start_events:] if x['method']=='PUT' and '/log/' in x['path'] and x['status']==200],30,'segment acknowledgement')
   old=c.job(retry)['attempts'][0]['attempt_id'];oldraw=(raw/(old+'.raw')).read_bytes()
   assert not any(x['path'].endswith('/outcome.json') for x in proxy.events[start_events:]),'missed before-outcome barrier'
   # Allow agent to consume the already-sent response; verify a second upload proves first completed.
   wait(lambda:len([x for x in proxy.events[start_events:] if x['method']=='PUT' and '/log/' in x['path'] and x['status']==200])>=2,8,'next upload after ack')
   c.stop('a',signal.SIGKILL)
   time.sleep(1.1) # let the follower consume the stable old prefix before a new grant
   c.agent('b',binary=binary,envextra={'SOL_RAW_CONSOLE':str(raw)})
   out=c.success(retry,90);assert(out/'x').read_bytes()==b'retry\n'
   job2=c.job(retry);new=job2['winner'];assert new!=old
   newraw=(raw/(new+'.raw')).read_bytes();newlogs=c.cli('job','logs',retry).stdout;assert newlogs==newraw
   # Read each old attempt segment through the actual API, in numeric sequence.
   st,_,b=c.api(f'/v1/jobs/{retry}/attempts/{old}/logs');assert st==200,(st,b)
   segs=json.loads(b)['segments'];oldbytes=b''
   for n,seg in enumerate(segs,1):
    assert seg['seq']==n,seg
    with urllib.request.urlopen(seg['get']['url'],timeout=15) as r:oldbytes+=r.read()
   oldcaptured=(raw/(old+'.raw')).read_bytes();assert oldcaptured.startswith(oldbytes)
   assert rf.wait(timeout=20)==0,(c.w/'retry-follow.err').read_bytes()
   assert (c.w/'retry-follow.raw').read_bytes()==oldbytes+newraw,'retry follower duplicated, skipped or mixed attempt bytes'
   assert new.encode() in (c.w/'retry-follow.err').read_bytes(),'no attempt transition marker'
   for attempt,capture in [(aid,captured),(new,newraw)]:
    outcome=proxy.outcomes[attempt];assert outcome['log_bytes']==len(capture) and not outcome['log_truncated'] and outcome.get('log_dropped',0)==0,outcome
   status=c.api('/v1/status');metrics=request('http://'+c.env['FLAME_METRICS_LISTEN']+'/metrics')
   assert status[0]==200 and metrics[0]==200
   snap=json.loads(status[2]);live=int(c.sql("select count(*) from attempts where state in ('LEASED','RUNNING')"));assert snap['running']==live==0 and snap['jobs']['SUCCEEDED']==2,snap
   assert b'flame_attempts_running 0' in metrics[2] and b'flame_jobs{state="SUCCEEDED"} 2' in metrics[2],metrics[2]
   evidence={'job':j,'attempt':aid,'captured_bytes':len(captured),'follower_bytes':len(shown),'retry_job':retry,'old_attempt':old,'new_attempt':new,'old_published_bytes':len(oldbytes),'old_captured_bytes':len(oldcaptured),'new_captured_bytes':len(newraw),'status_before':snap_before,'live_rows_before':live_before,'outcomes':proxy.outcomes,'upload_events':proxy.events,'status':json.loads(status[2])}
   (E/'follow.json').write_text(json.dumps(evidence,indent=2))
   (E/'follow-metrics.txt').write_bytes(metrics[2]);(E/'follow-metrics-before.txt').write_bytes(metrics_before[2])
   print('follow PASS console == published == follower',len(captured),'retry prefixes isolated',old,new,flush=True)

def cancel_cli():
 import hashlib,datetime,io,tarfile,concurrent.futures
 def stamp():return datetime.datetime.now(datetime.timezone.utc).isoformat().replace('+00:00','Z')
 records=[]
 for abandoned in [False,True]:
  for order in ['race','cancel-first','success-first']:
   with Cluster('cancel-cli') as c:
    cap={'vcpus':1,'mem_mib':512,'disk_mib':8192}
    def register():
     n,s=uuid.uuid4().hex,uuid.uuid4().hex
     st,_,b=c.api(f'/v1/nodes/{n}/sessions/{s}','PUT',{'name':'fixture-'+n[:6],'arch':'amd64','capabilities':['firecracker'],'fc_version':'v1.19.0','capacity':cap},agent=True);assert st==200,(st,b)
     return n,s
    def claim(s):
     st,_,b=c.api(f'/v1/sessions/{s}/claims/{uuid.uuid4().hex}','PUT',{'free':cap},agent=True);assert st==200,(st,b);gs=json.loads(b)['grants'];assert len(gs)==1,gs;return gs[0]['attempt_id']
    j,st,b=c.submit(max_attempts=3);assert st==200,(st,b);n,s=register();old=claim(s)
    if abandoned:
     st,_,b=c.api(f'/v1/attempts/{old}/release','POST',{'session_id':s},agent=True);assert st==200,(st,b)
    else:wait(lambda:c.sql(f"select state from attempts where attempt_id='{old}'")=='LOST',20,'LOST grant')
    n2,s2=register();new=claim(s2)
    def upload(aid,nid,sid,label):
     buf=io.BytesIO()
     with tarfile.open(fileobj=buf,mode='w',format=tarfile.USTAR_FORMAT) as tw:
      data=label.encode();info=tarfile.TarInfo('x');info.size=len(data);info.mode=0o644;tw.addfile(info,io.BytesIO(data))
     payload=buf.getvalue();outcome={'version':1,'job_id':j,'attempt_id':aid,'node_id':nid,'session_id':sid,'state':'SUCCEEDED','reason':'ok','exit_code':0,'command_started':True,'started_at':stamp(),'ended_at':stamp(),'output_digest':'sha256:'+hashlib.sha256(payload).hexdigest(),'output_len':len(payload),'entries':1,'log_segments':0,'log_bytes':0,'log_truncated':False,'log_dropped':0}
     st,_,b=c.api(f'/v1/attempts/{aid}/uploads','POST',{'session_id':sid,'names':['output.tar','outcome.json']},agent=True);assert st==200,(st,b);urls=json.loads(b)['uploads']
     for name,body in [('output.tar',payload),('outcome.json',json.dumps(outcome).encode())]:
      u=urls[name];req=urllib.request.Request(u['url'],data=body,method='PUT',headers=u.get('headers',{}))
      with urllib.request.urlopen(req,timeout=15) as r:assert r.status==200
     return payload
    # Keep the replacement's outcome unpublished so the autonomous reaper cannot choose it.
    oldpayload=upload(old,n,s,'old-output')
    with Proxy(int(c.env['FLAME_LISTEN'].split(':')[1])) as cp:
     c.env['FLAME_URL']=cp.url;cp.drop_path='/v1/jobs/'+j+'/cancel'
     def cancel():return c.cli('job','cancel',j,'--json',check=False)
     def complete():return c.api('/v1/attempts/'+old+'/complete','POST',{'session_id':s},agent=True)
     if order=='cancel-first':cx=cancel();co=complete()
     elif order=='success-first':co=complete();cx=cancel()
     else:
      gate=threading.Barrier(3)
      def x():gate.wait();return cancel()
      def o():gate.wait();return complete()
      with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
       fx,fo=pool.submit(x),pool.submit(o);gate.wait();cx,co=fx.result(),fo.result()
     # Lost first CLI reply is uncertain; a replay must report the immutable published decision.
     replay=c.cli('job','cancel',j,'--json');cli_result=json.loads(replay.stdout)
     job=c.job(j);res=job['result'];assert cli_result==res,(cli_result,res)
     if order=='cancel-first' or abandoned:assert res['state']=='CANCELLED',res
     elif order=='success-first':assert res['state']=='SUCCEEDED',res
     assert job['attempts'][-1]['attempt_id']==new
     ar=c.sql(f"select state||' '||stop_requested from attempts where attempt_id='{new}'");assert ar in ['LEASED true','RUNNING true'],ar
     st,_,b=c.api(f'/v1/sessions/{s2}/heartbeats','POST',{'seq':1,'holding':[new],'free':cap},agent=True);assert st==200,(st,b);assert new in json.loads(b)['stop'],b
     st,_,b=c.api('/v1/jobs/'+j+'/result');assert st==200,(st,b);rr=json.loads(b);assert rr['result']==res
     if res['state']=='SUCCEEDED':
      with urllib.request.urlopen(rr['output']['url'],timeout=15) as r:assert r.read()==oldpayload
     co2=complete();assert co2[0]==200,(co2[0],co2[2])
     answer=json.loads(co2[2]);assert not answer.get('result') or answer['result']==res,answer
     st,_,b=c.api(f'/v1/sessions/{s2}/heartbeats','POST',{'seq':2,'holding':[],'stopped':[{'attempt_id':new,'reason':'stopped'}],'free':cap},agent=True);assert st==200,(st,b)
     record={'abandoned':abandoned,'order':order,'job':j,'old_attempt':old,'replacement':new,'first_cli_exit':cx.returncode,'first_complete_status':co[0],'cli_replay':cli_result,'replacement_before_stop':ar,'dropped_reply':cp.drop_done}
     records.append(record);print('CLI cancel PASS',abandoned,order,res['state'],'lost reply replay matched',flush=True)
 (E/'cancel-cli.json').write_text(json.dumps(records,indent=2))

def caps():
 with Cluster('logcaps') as c:
  raw=c.w/'raw';raw.mkdir();binary=pathlib.Path(os.environ['SOL_CAPTURE_AGENT']);c.agent('a',binary=binary,envextra={'SOL_RAW_CONSOLE':str(raw),'SOL_TEST_LOG_CAP':'1024'})
  probe,st,b=c.submit('true');assert st==200,(st,b);c.success(probe)
  probe_console=(raw/(c.job(probe)['winner']+'.raw')).read_bytes()
  suffix=probe_console.splitlines(keepends=True)[-1];assert b'reboot: Restarting system' in suffix,suffix
  cap=1024;records=[]
  for delta in [-1,0,1]:
   # A real block-I/O barrier lets us count all boot bytes before selecting guest output.
   # Block 16384 is unused trailing space in the owned 64 MiB + record output drive.
   command="printf SOL-READY; n=; while [ -z \"$n\" ]; do n=$(dd if=/dev/vdc bs=4096 skip=16384 count=1 iflag=direct 2>/dev/null | tr -d '\\000'); [ -n \"$n\" ] || sleep 0.05; done; head -c \"$n\" /dev/zero"
   j,st,b=c.submit(command,resources={'log_mib':1},timeout_s=15);assert st==200,(st,b)
   job=wait(lambda:(x if (x:=c.job(j)).get('attempts') else None),20,'cap grant');aid=job['attempts'][0]['attempt_id'];rawpath=raw/(aid+'.raw')
   wait(lambda:rawpath.exists() and b'SOL-READY' in rawpath.read_bytes(),15,'guest block-I/O barrier')
   time.sleep(.1);prefix=rawpath.read_bytes();assert prefix.endswith(b'SOL-READY'),prefix
   payload=cap+delta-len(prefix)-len(suffix);assert payload>=0,('invalid prefix size',len(prefix))
   drive=c.w/'state/a/attempts'/aid/'output.drive'
   with open(drive,'r+b',buffering=0) as f:
    f.seek(64<<20);f.write((str(payload)+'\n').encode().ljust(4096,b'\0'));os.fsync(f.fileno())
   c.success(j,30);captured=rawpath.read_bytes()
   assert len(captured)==cap+delta,('invalid exact-boundary trial',len(captured),cap+delta,len(prefix),len(suffix))
   assert captured.startswith(prefix+b'\0'*payload)
   logs=c.cli('job','logs',j).stdout
   assert logs==captured[:cap],('stored prefix mismatch',len(logs),len(captured))
   st,_,b=c.api('/v1/jobs/'+j+'/result');assert st==200,(st,b);result=json.loads(b)
   with urllib.request.urlopen(result['outcome']['url'],timeout=15) as r:outcome=json.loads(r.read())
   assert outcome['log_bytes']==min(cap,len(captured)) and outcome['log_truncated']==(delta>0) and outcome.get('log_dropped',0)==max(delta,0),outcome
   st,_,b=c.api(f'/v1/jobs/{j}/attempts/{aid}/logs');assert st==200,(st,b);segs=json.loads(b)['segments']
   assert [x['seq'] for x in segs]==list(range(1,len(segs)+1)) and outcome['log_segments']==len(segs),outcome
   records.append({'delta':delta,'cap':cap,'prefix_bytes':len(prefix),'generated_bytes':payload,'shutdown_bytes':len(suffix),'captured':len(captured),'stored':len(logs),'outcome':outcome,'segment_count':len(segs),'job':j})
   print('actual console cap trial PASS',delta,'captured',len(captured),'stored',len(logs),'segments',len(segs),flush=True)
  (E/'logcaps.json').write_text(json.dumps(records,indent=2))

def admit():
 import concurrent.futures,math
 with Cluster('admit',extra={'FLAME_SUBMIT_RATE':'0.5','FLAME_SUBMIT_BURST':'2','FLAME_MAX_SUBMITS':'4'}) as c:
  existing,st,b=c.submit('sleep 15; echo established > out/x');assert st==200,(st,b)
  c.agent('a');wait(lambda:c.sql(f"select count(*) from attempts where job_id='{existing}' and command_started")=='1',40,'established execution')
  initial=c.job(existing);time.sleep(2.1) # return the token consumed by the established submit
  rows=[];accepted=[];rejected=[]
  def burst(label):
   gate=threading.Barrier(4)
   def one(i):
    j=uuid.uuid4().hex;body={'image':'sol:x86','command':['sh','-c','echo burst > out/x']}
    gate.wait();begin=time.monotonic();st,h,b=c.api('/v1/jobs/'+j,'PUT',body);end=time.monotonic()
    return {'label':label,'id':j,'invoke':begin,'response':end,'status':st,'retry_after':h.get('Retry-After'),'body':json.loads(b)}
   with concurrent.futures.ThreadPoolExecutor(max_workers=3) as pool:
    fs=[pool.submit(one,i) for i in range(3)];gate.wait();result=[f.result() for f in fs]
   rows.extend(result)
   for r in result:
    assert r['status'] in [200,429],r
    if r['status']==429:
     assert r['retry_after'] and int(r['retry_after'])>=1 and r['response']-r['invoke']<1,r
     rejected.append(r['id'])
    else:accepted.append(r['id'])
   return result
  first=burst('full');assert sum(x['status']==200 for x in first)==2,first
  boundary=min(x['invoke'] for x in first)+2
  time.sleep(max(0,boundary-.15-time.monotonic()));before=burst('before-refill');assert all(x['status']==429 for x in before),before
  time.sleep(max(0,boundary+.15-time.monotonic()));after=burst('after-refill');assert sum(x['status']==200 for x in after)==1,after
  # Check absence before retry. A refused ID has no job row and no durable spec.
  missing={j:int(c.sql(f"select count(*) from jobs where job_id='{j}'")) for j in set(rejected)}
  specs=c.cli('debug','bucket-ls','jobs/').stdout.decode();assert all(n==0 for n in missing.values()) and not any(j+'/spec.json' in specs for j in missing),(missing,specs)
  t0=min(x['invoke'] for x in first)
  for r in sorted(rows,key=lambda x:x['response']):
   observed=sum(x['status']==200 and x['response']<=r['response'] for x in rows)
   assert observed<=math.floor(2+.5*(r['response']-t0))+1e-9,(observed,r)
  retry=rejected[0];time.sleep(max(0,boundary+2.15-time.monotonic()));begin=time.monotonic()
  st,h,b=c.api('/v1/jobs/'+retry,'PUT',{'image':'sol:x86','command':['sh','-c','echo burst > out/x']});assert st==200,(st,b)
  latest=c.job(existing);assert latest['attempts'][0]['attempt_id']==initial['attempts'][0]['attempt_id'],latest
  out=c.success(existing,60);assert(out/'x').read_bytes()==b'established\n'
  for j in accepted+[retry]:c.success(j,60)
  data={'requests':rows,'refused_rows_before_retry':missing,'refused_specs_before_retry':0,'retry_id':retry,'retry_time':begin,'existing_initial':initial,'existing_final':c.job(existing)}
  (E/'admit.json').write_text(json.dumps(data,indent=2));print('admission PASS 2/3 initial, 0/3 before refill, 1/3 after, refused IDs absent, retry accepted, established output correct',flush=True)

def reserve():
 all_records=[]
 for launcher in ['sdk','config-file']:
  c=Cluster('reserve-'+launcher);mnt=c.w/'state/a';mnt.mkdir(parents=True)
  c.cmd(['mount','-t','tmpfs','-o','size=640m','flame-sol-reserve',str(mnt)])
  try:
   c.start()
   with Proxy(int(c.env['FLAME_LISTEN'].split(':')[1])) as cp:
    c.agent('a',flags=['--launcher',launcher,'--jailer','/opt/lab-firecracker/bin/jailer','--disk-reserve-mib','128','--cache-mib','192'],envextra={'FLAME_URL':cp.url})
    wait(lambda:c.sql("select count(*) from nodes where state='ACTIVE'")=='1',20,'agent register')
    def avail():
     v=os.statvfs(mnt);return v.f_bavail*v.f_frsize,v.f_frsize
    reserve=128<<20;fill=mnt/'private-fill';fd=os.open(fill,os.O_RDWR|os.O_CREAT,0o600)
    def set_free(target):
     current,block=avail();assert target%block==0
     old=os.fstat(fd).st_size;new=old+current-target;assert new>=0,(old,current,target)
     if new>old:os.posix_fallocate(fd,old,new-old)
     else:os.ftruncate(fd,new)
     os.fsync(fd);measured,_=avail();assert measured==target,('invalid threshold trial',target,measured)
     return measured,block
    try:
     # No claim can fit on either side of the raw reserve alone; a drive/log reservation is also owed.
     block=avail()[1];low,_=set_free(reserve-block)
     j,st,b=c.submit('echo reserve-ok > out/x');assert st==200,(st,b)
     time.sleep(2.2);assert not c.job(j).get('attempts'),c.job(j)
     low_events=[x for x in cp.events if 'free' in x][-3:];assert low_events and all(x['free']['disk_mib']==0 for x in low_events[-1:]),low_events
     above,_=set_free(reserve+block);time.sleep(2.2);assert not c.job(j).get('attempts'),c.job(j)
     above_events=[x for x in cp.events if 'free' in x][-3:];assert above_events[-1]['free']['disk_mib']==0,above_events
     # The job reserves 208 MiB (scratch+output+logs), so probe that admission boundary too.
     disk=int(c.sql(f"select disk_mib from jobs where job_id='{j}'"));threshold=reserve+(disk<<20)
     below_at=len(cp.events);below_claim,_=set_free(threshold-block)
     def below_report(kind):return [x for x in cp.events[below_at:] if 'free' in x and kind in x['path'] and x['free']['disk_mib']==disk-1]
     wait(lambda:below_report('/heartbeats'),6,'next heartbeat advertises below-job threshold')
     wait(lambda:below_report('/claims/'),6,'fresh claim advertises below-job threshold')
     assert not c.job(j).get('attempts'),c.job(j)
     below_events=[x for x in cp.events[below_at:] if 'free' in x]
     next_event=len(cp.events);above_claim,_=set_free(threshold+block)
     # Observe the real jailed VMM and record confinement while it runs.
     # Use a long enough second fixture to inspect; this first fixture confirms recovery.
     out=c.success(j,60);assert(out/'x').read_bytes()==b'reserve-ok\n'
     second,st,b=c.submit('echo SOL-CONFINED; sleep 3; echo second > out/x');assert st==200,(st,b)
     # Release private filler to leave headroom for jail copies and the second launch.
     os.ftruncate(fd,0)
     cg=pathlib.Path('/sys/fs/cgroup/flamethrower/agent-'+c.id+'-a')
     def vm():
      for pid in cgroup_pids(cg):
       try:
        if pathlib.Path(f'/proc/{pid}/comm').read_text().strip()=='firecracker':return pid
       except FileNotFoundError:pass
     pid=wait(vm,30,'second jailed VMM')
     wait(lambda:any(b'SOL-CONFINED' in f.read_bytes() for f in (mnt/'attempts').glob('*/log/*.log')),10,'guest executes inside jail')
     status=pathlib.Path(f'/proc/{pid}/status').read_text();fields=dict(line.split(':',1) for line in status.splitlines() if ':' in line)
     assert fields['Uid'].split()==['64000']*4 and int(fields['CapEff'].strip(),16)==0 and fields['NoNewPrivs'].strip()=='1' and fields['Seccomp'].strip()=='2',fields
     assert os.readlink(f'/proc/{pid}/ns/mnt')!=os.readlink('/proc/self/ns/mnt')
     out=c.success(second);assert(out/'x').read_bytes()==b'second\n'
     wait(lambda:not cgroup_pids(cg),5,'empty jailed cgroup')
     wait(lambda:not list((mnt/'attempts').glob('*')),5,'attempt/chroot cleanup')
     record={'launcher':launcher,'allocation_unit':block,'reserve':reserve,'below_reserve':low,'above_reserve':above,'job_disk_mib':disk,'below_job_threshold':below_claim,'below_job_reports':below_events,'above_job_threshold':above_claim,'low_free_reports':low_events,'above_free_reports':above_events,'post_threshold_reports':[x for x in cp.events[next_event:] if 'free' in x],'second_vmm':pid,'confinement':{k:fields[k].strip() for k in ['Uid','CapEff','NoNewPrivs','Seccomp']},'cgroup_empty':True,'attempt_dirs_empty':True}
     all_records.append(record);print('reserve PASS',launcher,'measured byte thresholds',low,above,below_claim,above_claim,'unit',block,'jail cleaned, second job correct',flush=True)
    finally:os.close(fd)
    c.close()
  finally:
   # If an assertion failed before close, stop exact recorded owned PIDs before unmount.
   c.close();c.cmd(['umount',str(mnt)])
 (E/'reserve.json').write_text(json.dumps(all_records,indent=2))

if __name__=='__main__':
 case=sys.argv[1]
 import hashlib
 print('driver sha256',hashlib.sha256(pathlib.Path(__file__).read_bytes()).hexdigest(),'test HEAD',subprocess.check_output(['git','rev-parse','HEAD'],cwd=ROOT).decode().strip(),flush=True)
 lock=open('/run/lock/flamethrower-gate.lock','w');fcntl.flock(lock,fcntl.LOCK_EX)
 {'s4-left-down':left_down,'s5-placement':placement,'s5-endpoints':endpoints,'s6-follow':follow,'s8-admit':admit,'s8-reserve':reserve,'s6-caps':caps,'s4-cancel-cli':cancel_cli}[case]()
