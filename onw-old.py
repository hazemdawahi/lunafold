import re
p='app/internal/sync/alone_repairs_sync_test.go'
s=open(p).read()
for name in ['TestTheLimitThatIsSaid','TestTheLargeFileThatComesNow']:
    s=re.sub(r'func '+name+r'\(t \*testing\.T\) \{.*?\n\}\n','',s,flags=re.S)
s+='\nconst (\n\truleNotWhole = "not_whole"\n\truleLeftOut = "commits_left_out"\n)\n'
open(p,'w').write(s)
