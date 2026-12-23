#!/usr/bin/env python3
"""Remove only recorded, quiescent lane fixtures and the container IDs this lane created."""
import json,os,pathlib,re,shutil,subprocess,sys
import host_runs
ROOT=pathlib.Path.cwd();E=ROOT/'agent_work/adversarial/sol/evidence/237'
owned={};pattern=r'fixture (/tmp/flamethrower-sol-[^\s]+) schema/prefix (sol_[0-9a-f]+)'
for log in E.glob('*.log'):
 for directory,prefix in re.findall(pattern,log.read_text()):owned[directory]=prefix
# The invalid first proxy trial failed during close before its usual fixture receipt.
owned['/tmp/flamethrower-sol-repair237-9e4mtmy5']='sol_6fb5a350013e'
before=host_runs.snapshot();inventory=[];cg_roots=set()
for directory,prefix in sorted(owned.items()):
 w=pathlib.Path(directory)
 assert w.parent==pathlib.Path('/tmp') and w.name.startswith('flamethrower-sol-')
 if not w.exists():continue
 pids=[]
 for f in w.glob('*.pid'):
  pid=int(f.read_text());p=pathlib.Path('/proc')/str(pid)
  if p.exists():
   state=(p/'stat').read_text().split(') ',1)[1].split()[0]
   assert state=='Z',('recorded owned process still alive; refusing cleanup',pid,w)
  pids.append(pid)
 for log in w.glob('*.log'):
  for line in log.read_text(errors='replace').splitlines():
   try:item=json.loads(line)
   except ValueError:continue
   node=item.get('node','')
   if item.get('msg')=='flame-agent starting' and node.startswith(prefix+'-'):cg_roots.add(pathlib.Path('/sys/fs/cgroup/flamethrower')/('agent-'+node))
 inventory.append({'directory':directory,'prefix':prefix,'recorded_pids_departed':pids})
for cg in cg_roots:
 for f in cg.glob('**/cgroup.procs'):assert not f.read_text().strip(),('owned cgroup still has processes',f)
versions=json.loads((E/'versions.json').read_text());containers=[]
for name in ['postgres','seaweedfs']:
 cid=versions[name]['id'];info=json.loads(subprocess.check_output(['docker','inspect',cid]))[0]
 labels=info['Config']['Labels'];assert labels['com.docker.compose.project']=='flamethrower-adv-sol'
 assert labels['com.docker.compose.project.working_dir']==str(ROOT)
 containers.append({'service':name,'container':cid,'pid_before_cleanup':info['State']['Pid']})
subprocess.run(['docker','compose','-p','flamethrower-adv-sol','down','-v'],cwd=ROOT,check=True)
for item in inventory:shutil.rmtree(item['directory'])
for cg in cg_roots:
 if cg.exists():
  for d in sorted([p for p in cg.glob('**/*') if p.is_dir()],key=lambda p:len(p.parts),reverse=True):d.rmdir()
  cg.rmdir()
after=host_runs.verify(before)
record={'owned_fixture_inventory':inventory,'container_inventory':containers,'owned_processes_departed':True,'owned_cgroups_empty':True,'owned_cgroup_count':len(cg_roots),'unrelated_before':before,'unrelated_after':after}
(E/'cleanup.json').write_text(json.dumps(record,indent=2)+'\n')
print('Cleanup PASS:',len(inventory),'recorded directories;',len(cg_roots),'empty owned cgroups; private services/volumes removed; unrelated named runs accounted for')
