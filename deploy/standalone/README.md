# Portainer CE 2.45.6 — Docker Standalone controls

Nhánh `codex/standalone-stack-controls` dùng Portainer CE 2.45.6. Để thử code mới nhất, [build từ mã nguồn của nhánh](#build-và-chạy-bằng-docker-compose). Mỗi lần push branch, GitHub Actions chạy kiểm thử. Chỉ tag khớp [VERSION](VERSION) mới kích hoạt xuất bản các image lên GHCR. Xem [quy trình phát hành](RELEASE.md).

## Kiểm thử trên host khác

- **Docker Local** dùng Server, Docker socket và mount thư mục Docker volumes (`DOCKER_VOLUMES_ROOT:-/var/lib/docker/volumes`) để duyệt/tải/sửa file trong volume trực tiếp. **Docker Agent** cần [Agent cùng phiên bản](agent/Dockerfile) để có đủ số liệu host, tính năng ghi volume và build Compose được quản lý.
- **Git Credentials** chỉ lưu khóa giải mã trên Server. Nếu chuyển dữ liệu, [sao lưu khóa riêng](gitops/GIT-CREDENTIALS.md#sao-lưu-và-khôi-phục) trước khi khôi phục.
- **Daily files** cần [image logsync](LOG-DAILY.md) trên từng Docker host chạy lịch. **Traffic** cần [bộ image HAProxy và Data Plane API](traffic/README.md) trên host chạy gateway.

## Phạm vi

- [Remote browser với Firefox ESR](REMOTE-BROWSER.md) là PoC cho quản trị viên mở giao diện web trên loopback của container qua Docker Local hoặc Agent. Tính năng tắt mặc định.
- [Image sync](IMAGE-SYNC.md) cho phép quản trị viên chép image thẳng giữa các Docker host qua Agent, giới hạn băng thông và theo dõi tiến độ.
- [Git Credentials](gitops/GIT-CREDENTIALS.md) cho phép dùng chung tài khoản Git và PAT giữa nhiều repo, giới hạn máy chủ, phạm vi repo, user và team. Dùng **Save as credential** để chuyển Source cũ, **Assign sources** để thử và áp dụng theo nhóm, **Usage** để kiểm tra các Source và Workflow liên quan.
- [Git deployments](gitops/README.md) lưu lịch sử triển khai, xem trước thay đổi và bật phê duyệt riêng từng stack trên Docker Local và Agent.
- [Network map](NETWORK-MAP.md) liên kết stack, service, container, volume và network giữa các môi trường. Có thể lưu và chia sẻ sơ đồ **Infrastructure**, xem trạng thái tài nguyên và theo dõi lưu lượng thực tế qua HAProxy.
- [Global Monitoring và Monitoring](METRICS.md) hiển thị CPU, RAM, dung lượng, trạng thái host và các service có tải cao. Tự làm mới sau ít nhất 30 giây kể từ khi nhận kết quả trước.
- [Advanced Audit Logs](ADVANCED-AUDIT.md) ghi hoạt động quản trị vào Logs, cấu hình retention, tra cứu sau khi xóa stack và chuyển sự kiện qua [Vector](audit-vector/README.md).
- [Log mappings](LOG-MAPPINGS.md) hỗ trợ xem trước raw text và trường có cấu trúc, cấu hình [retention](LOG-MAPPINGS.md#retention-cho-file-host), tra cứu **View logs** theo thời gian và container trong archive Host, đồng bộ [file theo ngày](LOG-DAILY.md). Có thể dùng [Managed Vector](LOG-AGENT.md) hoặc [External Vector](LOG-EXTERNAL-VECTOR.md) và xuất log tới [S3](LOG-S3.md), [Loki](observability/README.md) hoặc [Elasticsearch](LOG-ELASTICSEARCH.md).
- [Volumes](VOLUME-TEXT-EDITOR.md) liệt kê volume liên quan trong stack và lọc theo container. **Browse** hỗ trợ sửa file văn bản, tạo nhiều cấp thư mục và tải nhiều file cùng lúc.

- Tùy chỉnh tên, logo, favicon, màu, font và bố cục tại **Settings → Appearance**.
  Xem [hướng dẫn Appearance](../../docs/customization/appearance.md).

- [Container resource limits](RUNTIME-LIMITS.md) cho phép admin tự động giới hạn CPU, RAM, lớp ghi và log Docker khi tạo container hay deploy Compose. Ngân sách dùng chung theo Docker host trên Local và Agent. Mặc định tắt.

- [Settings → Resource Policies](RESOURCE-POLICIES.md) hướng dẫn giới hạn Compose build, deploy và runtime dùng chung giữa Local và Agent.
- [Bảo vệ tài nguyên Docker host](ADAPTIVE-RESOURCES.md) hướng dẫn Observe Only, Static, Hybrid, điều chỉnh CPU/RAM và kiểm soát build tại Monitoring.
- [Memory protection](MEMORY-PROTECTION.md) hướng dẫn xếp thứ tự giữ container, mô phỏng thiếu RAM, đồng bộ với Agent và mở cách ly thủ công.
- Chính sách build Compose được quản lý: tối đa 50% CPU/RAM mỗi Docker host,
  mặc định một build/lần. Tại **Settings → Compose build policy**, admin có thể
  cho phép host networking khi build hoặc chuyển sang legacy Compose build.
  Managed build qua Agent cần image Agent tùy chỉnh đi kèm để hỗ trợ luồng BuildKit.
  Xem [hướng dẫn build policy](BUILD-POLICY.md).
- [Access control](ROLE-MANAGEMENT.md) quản lý Team, role theo từng Docker daemon, kiểm tra quyền và lịch sử. [Năm role cũ](ROLES.md) vẫn có hiệu lực cho môi trường chưa bật Enforced.
- UI ánh xạ Vault theo service/stack và inventory có thống kê, bộ lọc theo
  environment, stack, tên biến, path và key. Portainer đọc giá trị Vault khi
  deploy nếu đã bật injection; xem [hướng dẫn Vault mappings](VAULT-MAPPINGS.md).
- Chính sách theo stack, user/team và thao tác: `view`, `config.upload`,
  `config.apply` (bao gồm rollback), `deploy` (start/stop), `edit` (Compose/image).
- Tab **Configuration & permissions** trong stack Compose tạo bằng editor/upload.
- Admin khai báo trước service và đường dẫn file đích. Operator chọn một mục đã
  khai báo; nội dung upload không được dùng làm Compose hoặc đường dẫn host.
- Bản nháp và bản đang áp dụng tách biệt. File UTF-8 `.yaml`, `.yml`, `.json`,
  `.conf`, tối đa 1 MiB; YAML/JSON được kiểm tra cú pháp, `.conf` được ứng dụng kiểm
  tra khi khởi động. Tối đa 100 revisions/stack và 200 sự kiện gần nhất.
- File bất biến có UUID, SHA-256, người upload và thời gian. Mount chỉ đọc;
  apply giữ image ID hiện tại, không build/pull, không cập nhật service phụ thuộc,
  không prune service khác. Compose chờ service running/healthy tối đa 90 giây.
  Nên khai báo healthcheck kiểm tra cấu hình và trạng thái thực của ứng dụng.
- Chỉ cập nhật active revision khi deploy thành công. Khi thất bại, tự tạo lại
  service với bản trước. Nếu phục hồi cũng thất bại hoặc server bị ngắt, giữ
  pending revision/image trong DB; admin dùng **Recover previous configuration**.
- Bản có `AppliedAt` mới được rollback. Các thao tác dùng version để từ chối
  dữ liệu cũ và được tuần tự hóa với update/start/stop của stack.

Quản lý phiên bản cấu hình ở tab stack hỗ trợ **Linux Docker socket cục bộ, Compose một file**.
Chưa hỗ trợ remote Docker TCP, Agent/Edge, Git/auto-update, Swarm, Kubernetes,
Compose nhiều file hoặc Portainer chạy trực tiếp trên Windows. Docker Desktop
Linux containers chạy được khi Portainer và daemon dùng chung đường dẫn Linux.
API từ chối môi trường không phù hợp thay vì áp dụng nhầm đường dẫn mount.
Volume browser (duyệt, tải lên nhiều file, tạo thư mục, đổi tên, xóa và sửa text) hỗ trợ cả **Docker Local** (Linux Docker socket có mount thư mục volumes) và **Docker Agent**; xem phạm vi chi tiết ở [VOLUME-TEXT-EDITOR.md](VOLUME-TEXT-EDITOR.md).

### Tài liệu vận hành Vector

Xem [hot reload trên Local và Agent](LOG-VECTOR-11G-PLAN.md), [quota và retention](LOG-VECTOR-11H.md), [cảnh báo giao nhận](LOG-VECTOR-11I.md) và [nâng cấp, thử tải, xử lý mất kết nối](LOG-VECTOR-11J.md).

## Quyền và ranh giới tin cậy

Với **Enforced**, xem [quy tắc phân quyền theo Team](ROLE-MANAGEMENT.md). Phần sau mô tả **Legacy** và quyền đang dùng trong **Comparison**.

Quyền thực tế là giao của quyền environment + quyền sở hữu stack CE hiện có +
operation policy. Grant user và team cộng gộp; mọi grant phải có `view`. Admin
luôn được phép. `edit` và `deploy` đều cần cho API update Compose vì API đó cũng
triển khai ngay. Xóa stack cũng cần cả hai. Policy chỉ admin được sửa; policy
rỗng chỉ cho admin. Stack chưa bật policy giữ hành vi CE cũ.

Khi một environment có stack policy, các thao tác Docker trực tiếp, exec/attach,
archive/export, volume browser và tạo stack tùy ý bị chặn với non-admin,
**trừ Environment Admin** được gán rõ ràng trong environment đó. Public Docker
webhooks và auto-update Git cũng bị chặn ở environment có policy hoặc role mới;
chúng không mang danh tính/thao tác đã được cấp quyền.
Stack chưa có policy cũng không thể được non-admin (trừ Environment Admin) sửa ở
environment này. Điều này ngăn việc tạo container khác mount Docker socket hoặc
mount dữ liệu của stack để vượt quyền. Admin tiếp tục có Docker API đầy đủ.
Các màn hình Docker khác vẫn có thể hiển thị thao tác chung, nhưng API trả 403.

Người được cấp `edit` có thể thay Compose và image, vì vậy đây là quyền triển khai
đáng tin cậy, có thể tác động tới Docker host theo cấu hình bảo mật environment.
Không cấp `edit` cho người chỉ vận hành cấu hình. Docker socket/SSH ngoài
Portainer và container đã có đặc quyền host không nằm dưới RBAC của Portainer.
Nên dùng environment dành riêng cho các stack cần chính sách này.

Người không phải admin và không phải Environment Admin chỉ được tạo container
mang nhãn `com.docker.compose.project` của một stack Portainer (kể cả nhãn kế
thừa từ image) khi có quyền trên stack đó. Quyền truy cập và xuất log dựa vào
nhãn này. Container đã tạo trước đó cần được rà bằng tay. Biến môi trường của
container hạ tầng do Portainer quản lý và Vector ngoài chỉ hiển thị cho admin
toàn cục.

Khi bật OAuth và ẩn form đăng nhập nội bộ, admin đầu tiên vẫn đăng nhập bằng mật
khẩu tại `#!/internal-auth` nếu nhà cung cấp danh tính gặp sự cố.

File Compose được kiểm tra bằng đúng các biến mà lúc deploy nhìn thấy: biến của
stack, file `.env`, và biến server có tiền tố `PORTAINER_` hoặc `COMPOSE_`.
Stack dựa vào biến khác của server (ví dụ `${HOSTNAME}`) không nhận được giá trị.

Đã bật policy thì không chuyển stack sang Git hoặc migrate qua API. Những đường
này cần thiết kế riêng để bảo toàn lịch sử file và kiểm tra quyền.

## Build và chạy bằng Docker Compose

Trên host Linux đã cài Docker Engine, BuildKit và Docker Compose v2, chạy từ thư mục gốc repo. Với bản clone có sẵn, chuyển sang `codex/standalone-stack-controls` và dùng `git pull --ff-only` trước khi build. Server điều khiển Docker qua socket và đọc số liệu từ thư mục gốc của host được mount chỉ đọc.

```sh
sudo install -d -m 0700 /var/lib/portainer-stack-configs
docker compose -f deploy/standalone/compose.yaml build
docker compose -f deploy/standalone/compose.yaml up -d --no-build
docker compose -f deploy/standalone/compose.yaml logs portainer
```

Mở `https://localhost:9445`. Cổng chỉ bind localhost. Compose dùng volume data
riêng theo project `portainer-custom`; không tự gắn DB của một Portainer khác.
Lần đầu lấy setup token từ `docker compose -f deploy/standalone/compose.yaml logs
portainer` để tạo admin, rồi thêm environment **Docker Standalone / Socket** nếu
chưa có. Thư mục cấu hình phải được mount vào Portainer **cùng đường dẫn tuyệt
đối trên host**; đừng đổi riêng `target` hoặc biến môi trường.

Biến tùy chọn: `PORTAINER_HTTPS_PORT` (9445), `STACK_CONFIG_ROOT`
(`/var/lib/portainer-stack-configs`), `PORTAINER_IMAGE` (`portainer-custom:2.45.6`). Nếu đổi root phải di chuyển cả lịch sử file
và mount tương ứng trước khi khởi động lại. Không chạy đồng thời nhiều instance
Portainer ghi vào cùng DB/root.

Dockerfile build từ source dùng Go 1.26.12, Node 22.22.1 và lockfile pnpm trong repo.
`--ignore-pnpmfile` giữ frozen lockfile khi checkout CE không chứa pnpmfile của
quy trình build upstream.

Nếu dùng Agent hoặc đồng bộ file log theo ngày, build các image cần thiết từ cùng commit với Server.

```sh
docker build -f deploy/standalone/agent/Dockerfile -t orggem/portainer-agent:local .
docker build -f deploy/standalone/logsync/Dockerfile -t orggem/portainer-logsync:local .
```

Đưa image tới đúng Docker host qua registry hoặc `docker save` và `docker load`. Cập nhật image của dịch vụ Agent và tạo lại container với các mount, biến môi trường và cổng đang dùng. Xem [yêu cầu khi ghi vào volume](VOLUME-TEXT-EDITOR.md#cấu-hình-agent-và-quyền-ghi).

Nếu đã build `dist/portainer` (Linux) và `dist/public` từ cùng commit, có thể dùng Dockerfile prebuilt.

```sh
docker build -f deploy/standalone/Dockerfile.prebuilt -t portainer-custom:2.45.6 .
docker compose -f deploy/standalone/compose.yaml up -d --no-build
```

Trên **Docker Desktop dùng Linux containers**, có thể dùng named volume thay
cho thư mục bind của Linux host. Trong PowerShell tại repository:

```powershell
docker volume create portainer_stack_configs
$env:STACK_CONFIG_ROOT = docker volume inspect portainer_stack_configs --format '{{.Mountpoint}}'
docker compose -f deploy/standalone/compose.yaml -f deploy/standalone/compose.desktop.yaml build
docker compose -f deploy/standalone/compose.yaml -f deploy/standalone/compose.desktop.yaml up -d --no-build
```

Nếu image `portainer-custom:2.45.6` đã có, bỏ qua dòng `build`. Giữ nguyên giá trị
`STACK_CONFIG_ROOT` khi chạy lại Compose; đây là đường dẫn **trong Docker daemon**,
không phải đường dẫn ổ C:/D:. Volume external không bị `compose down -v` xóa.

## Ví dụ cấp quyền

1. Admin tạo stack như bình thường và cấp quyền environment, ownership cho user
   hoặc team tương ứng. Bật **Allow stack management for non-administrators**.
2. Trong **Configuration & permissions**, cấp team A: View + Upload config +
   Apply / rollback config; chỉ cấp Deploy/Edit cho nhóm phát hành.
3. Admin khai báo `ID=app`, `Service=backend`,
   `Target=/etc/myapp/application.yaml`. Target có revision là bất biến.
4. Operator upload; reviewer chọn **Review**, xem nội dung và checksum; người có
   quyền apply chọn **Apply this version**. Bản cũ đã thành công có nút rollback.

API mới (đều cần xác thực):

| API                                                        | Quyền            |
| ---------------------------------------------------------- | ---------------- |
| `GET /api/stacks/{id}/controls`                            | view + ownership |
| `PUT /api/stacks/{id}/policy`                              | admin            |
| `PUT /api/stacks/{id}/configurations/targets`              | admin            |
| `POST /api/stacks/{id}/configurations`                     | config.upload    |
| `GET /api/stacks/{id}/configurations/{revision}/content`   | view             |
| `POST /api/stacks/{id}/configurations/{revision}/apply`    | config.apply     |
| `POST /api/stacks/{id}/configurations/{revision}/rollback` | config.apply     |
| `POST /api/stacks/{id}/configurations/recover`             | admin            |

Upload nhận JSON `{Version, TargetID, Filename, Content}`. Apply/rollback nhận
`{Version}`; UI tự gửi version hiện tại. Policy nhận `{Version, Grants}` với
`{UserID, Actions}` hoặc `{TeamID, Actions}`. Targets nhận `{Version, Targets}`.

## Vault

Global Admin cấu hình kết nối Vault theo environment. Với stack Compose dùng
Editor hoặc Upload, khai báo ánh xạ tại **Vault mappings** rồi bật đọc Vault khi
deploy. Portainer lấy giá trị theo path/key và truyền vào env của service tại
thời điểm triển khai. Xem [hướng dẫn vận hành](VAULT-MAPPINGS.md).

## Backup và vận hành

Nếu dùng Git Credentials, sao lưu riêng `/data/git-credentials.key` hoặc tệp được cấu hình qua `PORTAINER_GIT_CREDENTIAL_KEY_FILE`. Bản backup cơ sở dữ liệu chứa PAT đã mã hóa. Khi chuyển máy, cấp lại đúng khóa trên Portainer Server trước khi sử dụng các Source đã liên kết. Xem [Git Credentials](gitops/GIT-CREDENTIALS.md#sao-lưu-và-khôi-phục).

Trong **Settings → Back up Portainer → Store in S3**, admin nhập bucket, region,
prefix tùy chọn và giờ chạy hằng ngày theo UTC. Lưu cấu hình trước khi chọn
**Backup now** để chạy ngay. UI hiển thị kết quả lần chạy gần nhất. Ví dụ,
00:00 UTC tương ứng 07:00 tại Việt Nam. Nếu Portainer Server dừng qua giờ hẹn,
sau khi khởi động lại, hệ thống sẽ thử một lần cho mốc đã lỡ gần nhất rồi tiếp
tục lịch hằng ngày. Các mốc cũ hơn không được chạy bù riêng. Mỗi archive được
upload bằng một S3 PutObject và có giới hạn kích thước 5 GiB.

Portainer Server sử dụng IAM role với credentials tạm thời. Trên EC2, gắn
instance profile và bảo đảm container truy cập được IMDSv2. Ngoài AWS, cấu hình
IAM Roles Anywhere credential helper qua AWS profile và `credential_process`,
đồng thời cung cấp certificate và private key cho helper trong container. Cấp
role quyền `s3:PutObject` trên prefix đã chọn. Nếu bucket dùng SSE-KMS, cấp thêm
quyền KMS theo cấu hình của bucket. Xem [AWS SDK for Go](https://docs.aws.amazon.com/sdk-for-go/v2/developer-guide/configure-gosdk.html)
và [IAM Roles Anywhere](https://docs.aws.amazon.com/sdkref/latest/guide/access-rolesanywhere.html).

**Backup S3 phải được mã hóa**, vì archive chứa private key và các bí mật đã lưu.
Đặt biến `PORTAINER_BACKUP_PASSWORD_FILE` của Portainer Server trỏ tới một file
chứa passphrase (ví dụ Docker secret `/run/secrets/backup_password`) rồi khởi
động lại. Ký tự xuống dòng ở cuối file không tính vào passphrase. Object được
upload có đuôi `.tar.gz.encrypted`; khi restore, nhập đúng passphrase đó. Hãy
lưu passphrase ở nơi khác ngoài server: mất passphrase thì không khôi phục được.

- Lưu cấu hình mới hoặc bật lịch mà chưa có passphrase sẽ bị từ chối.
- Lịch đã lưu từ phiên bản cũ vẫn chạy **không mã hóa** và hiện cảnh báo, cho tới
  khi cấu hình passphrase.
- Khi cấu hình đã được lưu, hoặc đã có một lần backup chạy, kèm passphrase thì
  file bị mất, rỗng hoặc biến bị gỡ sẽ làm backup **lỗi**, không chuyển sang
  upload không mã hóa.

Các bản backup cũ đã upload vẫn không mã hóa. Hãy xóa hoặc mã hóa lại chúng, và
cân nhắc thay TLS key cùng mật khẩu registry nếu người khác từng đọc được bucket.

Backup bao gồm database, file dữ liệu Portainer và các revision cấu hình stack
còn được metadata tham chiếu trong `STACK_CONFIG_ROOT`. Portainer kiểm tra hash
trước khi tạo bản backup. File cấu hình còn lưu trên đĩa sau khi stack bị xóa
không còn metadata liên kết và cần được quản lý riêng. Dữ liệu ứng dụng trong
volumes và bind mounts vẫn cần cơ chế backup riêng. Không upload mật khẩu hoặc
private key vào phần cấu hình stack; dùng Vault cho secrets.

Để khôi phục, tải archive từ S3 rồi chọn **Restore Portainer from backup** khi
thiết lập Portainer mới. Mount `STACK_CONFIG_ROOT` tại đường dẫn đã cấu hình
trước đó và đặt `PORTAINER_STACK_CONFIG_ROOT` trỏ tới mount này. Các revision đã
có được kiểm tra hash, file xung đột sẽ khiến restore dừng trước khi thay database.
Backup tạo bằng phiên bản cũ không chứa revision file, nên cần khôi phục riêng
`STACK_CONFIG_ROOT` tương ứng với bản backup đó. Metadata thiếu file sẽ bị kiểm
tra hash từ chối apply.

Các field mới là bổ sung tùy chọn nên không cần migration phá hủy dữ liệu cũ.
Không rollback binary về CE gốc trên environment đang dựa vào operation policy:
CE gốc không hiểu các quyền mới. Cần cô lập quyền người dùng trước khi đổi binary.

## Kiểm chứng

Khi cập nhật Compose để xóa hoặc đổi tên service, override chỉ thêm mount vào
service còn được khai báo; không tạo lại service cũ và không tự chuyển cấu hình
sang tên service mới. Metadata, ActiveRevision và lịch sử được giữ nguyên. Nếu
deploy lỗi, Compose cũ được khôi phục trước khi stack rời trạng thái Deploying,
và target cũ vẫn giữ cấu hình để triển khai lại. Khi deploy thành công, admin có
thể dùng **Retire missing service target** trong tab Configuration, sau đó khai báo target mới cho service
thay thế. Lịch sử revision được giữ lại; target ID đã có lịch sử không được tái
sử dụng hoặc đổi sang service/path khác. Apply/rollback chỉ khả dụng khi target
và service còn tồn tại. Các thao tác ghi được khóa riêng theo từng stack, nên
healthcheck của stack A không giữ khóa thao tác của stack B.
Việc dọn container của service đã xóa/đổi tên vẫn theo tùy chọn `Prune` của
Compose update; retire target chỉ thay đổi metadata, không xóa container.

```sh
go test ./pkg/authorization ./api/stacks/stackconfig ./api/http/security \
  ./api/http/handler/stacks ./api/http/proxy/factory/docker \
  ./api/stacks/deployments ./api/http/handler/webhooks \
  ./api/http/handler/resourcecontrols
go test ./pkg/libstack/compose -run TestConfigOnly
pnpm typecheck
pnpm test app/react/docker/stacks/ItemView/StackControls/ConfigurationTab.test.tsx
python deploy/standalone/tests/smoke.py
```

Smoke test tạo Portainer/data/config volume và stack hai service có tên ngẫu
nhiên; thử quyền, upload, apply, lỗi nginx và tự phục hồi, rollback, readonly
mount, image ID và container service không liên quan. Test còn đổi/xóa service
đang có ActiveRevision qua API update thật, kiểm tra khôi phục Compose khi lỗi,
retire target, giữ lịch sử và áp dụng target thay thế. Script dọn tài nguyên do
chính nó tạo. Không chạy trên Docker host thiếu dung lượng hoặc đang nâng cấp.

Kết quả thực tế và giới hạn kiểm thử: [VALIDATION.md](VALIDATION.md).
