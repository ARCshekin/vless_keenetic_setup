# Connect to Keenetic router and check its config
## Step 1: establish connection

```
nc -vz 192.168.2.1 22
ssh admin@192.168.2.1  
```

## Step 2: check router info
Move from Keenetic CLI to Linux
```
exec sh
```
Check system info:
```
uname -a
mount | grep ' /opt '
df -h /opt
ls -la /opt
command -v opkg
free -m
```
Back to Keenetic CLI:
```
exit
```
