# All libraries and modules setup
## Step 0: establish ssh-connection
Authorize:
```
ssh admin@192.168.2.1  
```
Move to Linux shell:
```
exec sh
```
## Step 1: download archive
Since Keenetic `wget` comment does not support HTTPS connections, we need first to download archive to Mac, then transfer it to router
```
mkdir -p /tmp/xray-transfer
cd /tmp/xray-transfer

curl --fail --location \
  --output Xray-linux-mips32le.zip \
  https://github.com/XTLS/Xray-core/releases/download/v26.11.9/Xray-linux-mips32le.zip
```
Shasum verification:
```
shasum -a 256 Xray-linux-mips32le.zip
```

## Step 2: transfer archive to router
First we need to start HTTP-server on our computer
(Terminal 2) Get Mac IP :
```
ipconfig getifaddr en0
```
(Terminal 2) And start HTTP-server with this IP:
```
python3 -m http.server 8000 --bind <Your IP>
```
Then on router we want to download archive from out temporary server:
```
wget -O /opt/tmp/Xray-linux-mips32le.zip http://<Your IP>:8000/Xray-linux-mips32le.zip
```

Extract XRay and make it executable:
```
/opt/bin/busybox unzip -p Xray-linux-mips32le.zip xray_softfloat > /opt/bin/xray
chmod 755 /opt/bin/xray
```
Verification and cleaning:
```
/opt/bin/xray version
rm -f /opt/tmp/Xray-linux-mips32le.zip
```
