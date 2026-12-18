# Initial Vless run
## Step 0: establish connection with router
```
ssh admin@192.168.2.1
exec sh
```
Verify that  xray is still on router
```
/opt/bin/xray version
```

## Step 1: generate and prepare config
(Terminal 2) Get config:
```
go run ./get_subcription
go run ./transfer_config
```
(Terminal 2) Prepare it:
 ```
mkdir -p /tmp/xray-config-transfer
cp xray-config.json /tmp/xray-config-transfer/
chmod 600 /tmp/xray-config-transfer/xray-config.json
 ```
(Terminal 2) Shasum for consistency check:
```
shasum -a 256 /tmp/xray-config-transfer/xray-config.json
```

## Step 2: transfer config to router
First we need to start HTTP-server on our computer (Terminal 2) Get Mac IP :
```
ipconfig getifaddr en0
```
(Terminal 2) And start HTTP-server with this IP:
```
python3 -m http.server 8000 --bind <Your IP>
```
On router we create folder and load file from Mac server:
```
mkdir -p /opt/etc/xray
wget -O /opt/etc/xray/config.json http://<Your IP>:8000/xray-config.json
chmod 600 /opt/etc/xray/config.json
```
Shasum check: 
```
/opt/bin/busybox sha256sum /opt/etc/xray/config.json
```
## Step 3: start XRay
Start XRay server on router:
```
sed -i 's/"loglevel": "warning"/"loglevel": "debug"/' /opt/etc/xray/config.json
/opt/bin/xray run -config /opt/etc/xray/config.json
```

(Terminal 2) And connect to it through SOCKS5-port on laptop:
```
nc -vz 192.168.2.1 1080
```
(Terminal 2) get your IP through regular IP and XRay:
```
curl --fail --silent https://api.ipify.org
echo
curl --fail --silent \
  --proxy socks5h://192.168.2.1:1080 \
  https://api.ipify.org
echo
```