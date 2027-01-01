# Triển khai Git Compose trên Docker Standalone

Để dùng chung tài khoản và PAT cho nhiều repository, xem [Git Credentials](GIT-CREDENTIALS.md).

## Deployments trên Docker Local và Agent

Chọn **Stacks → tên stack → Deployments**. Với stack do Portainer quản lý, tab này cũng có thể mở từ liên kết deployment của dịch vụ trong **Traffic**.

- Với stack Git, Portainer Admin chọn chế độ triển khai cho từng stack. Người xem cần quyền xem stack, môi trường và Git Source.
- Stack tạo bằng Editor hoặc upload Compose hiển thị các lần tạo, cập nhật, start và redeploy kể từ khi nâng cấp. Mỗi stack giữ tối đa 100 sự kiện, mỗi trang 10 sự kiện. Giao diện làm mới sau 30 giây hoặc khi chọn **Refresh**. Trạng thái đã lưu vẫn đọc được khi mất kết nối.
- Với stack Compose đang hoạt động trên Docker Standalone qua Unix socket hoặc Agent thông thường, người có quyền Deploy có thể chọn **Redeploy stack**. Xác nhận sẽ tạo lại container theo file và biến môi trường đã lưu. Có thể gián đoạn dịch vụ và mất dữ liệu nằm ngoài volume. Portainer không ép kéo lại image hoặc xóa service ngoài cấu hình. Compose vẫn tuân theo pull policy trong file.
- Kết quả thành công của redeploy Compose xác nhận Compose hoàn tất và Docker daemon trả về cùng ID. Kiểm tra health của ứng dụng trong **Containers**. Nếu Agent mất kết nối giữa chừng, kiểm tra trạng thái thực tế trước khi thao tác tiếp.
- **View deployment logs** mở Grafana theo môi trường, stack và khoảng thời gian của lần deploy khi có cấu hình Loki phù hợp và quyền quản trị môi trường. Với Agent, Loki cần HTTPS, địa chỉ truy cập được từ host và không dùng tệp token trên Portainer Server.

Stack external hoặc orphaned cần được Portainer quản lý trước. Tính năng này không chuyển file bind mount của **Configuration & permissions** sang host khác.

## Deployment mode và Deployment identity

Vào **Stacks → tên stack → Deployments** hoặc **App Delivery → Workflows → tên workflow → Deployments**. Chọn chế độ rồi bấm **Save deployment settings**. Chỉ Portainer Admin được thay đổi thiết lập.

| Deployment mode | Khi nhận webhook hoặc đến lịch kiểm tra Git | Khi cần triển khai |
| --- | --- | --- |
| **Manual** | Bỏ qua cả hai trigger trên stack này, kể cả khi dùng chung Source có lịch polling. | Người có quyền deploy bấm **Pull and redeploy** ở tab **Stack**. |
| **Automatic** | Kiểm tra quyền của **Deployment identity** trên từng lần chạy. Khi có commit mới, Portainer lấy mã nguồn, kiểm tra Compose, pull image và chạy Compose Up. | Theo dõi tài khoản, commit và kết quả trong lịch sử. |
| **Require approval** | Chỉ phát hiện thay đổi và chờ duyệt. | Admin dùng **Check changes**, kiểm tra bản xem trước rồi duyệt. Có thể yêu cầu hai admin hoặc kết quả CI đã ký. |

### Ví dụ bật Automatic cho một stack khi RBAC Enforced

1. Tạo hoặc chọn một tài khoản người dùng thường, ví dụ `release-operator`. Nên dùng tài khoản riêng cho tự động hóa. Không chọn Portainer Admin. Không cần cấp API key cho webhook.
2. Trong ma trận quyền của Docker host, gán team của tài khoản một role đang bật có `environment.view`, `stacks.view`, `stacks.deploy`, `git.view`, `git.deploy`. Giới hạn phạm vi vào đúng stack. Với Local và Agent trỏ cùng host, cấp đúng từng stack theo environment của nó. Nếu stack có Stack Policy riêng, tài khoản cũng cần được phép Deploy.
3. Cho tài khoản hoặc team quyền đọc Git Source. Nếu Source dùng Git Credential dùng chung, cấp thêm `credentials.use`. Kiểm tra quyền phù hợp cho network và registry riêng mà Compose sử dụng. **Deployment identity** xác định quyền Portainer khi chạy. Git Source vẫn quản lý thông tin đăng nhập Git.
4. Đảm bảo endpoint Docker Standalone đang online và có snapshot hiện hành. Chọn **Automatic → Deployment identity → release-operator**, sau đó lưu. Nếu danh sách trống, kiểm tra lại snapshot, phạm vi role và quyền đọc Source. Chỉ hỗ trợ Compose có checkout do Server quản lý, kết nối Unix socket hoặc Agent thông thường. Không hỗ trợ Edge, Swarm, Kubernetes, TCP Docker trực tiếp hoặc stack dùng compose-unpacker với đường dẫn tương đối trên host từ xa.
5. Bật **App Delivery → Sources → tên Source → Settings → Edit → Polling → Enable polling** và chọn chu kỳ, hoặc bật **Stack → Edit stack settings → Create a Webhook** và cấu hình CI gửi POST sau khi push. Polling áp dụng cho mọi stack liên kết Source. Webhook chỉ áp dụng cho stack đó. Giữ URL webhook bí mật. Khi cả hai đều tắt, lưu Automatic chỉ thiết lập quyền, chưa lên lịch chạy.
6. Push một commit vào nhánh theo dõi. Kiểm tra **Last detected**, **Last deployment attempt** và **Last successful deployment**. Khi SHA không đổi, mặc định Portainer bỏ qua. Việc đẩy image mới cùng tag lên registry không tạo commit Git. Cấu hình `ForceUpdate` có sẵn vẫn được tôn trọng.

**Khi quyền thay đổi.** Nếu tài khoản bị xóa, mất quyền, được nâng lên Portainer Admin, hoặc Docker host thay đổi, Portainer chặn tự deploy. Hệ thống kiểm tra lại quyền sau khi tải Git và trước Compose Up. Nếu bị chặn trong lúc pull, image có thể đã tải vào cache nhưng Compose Up chưa chạy. Khi đổi môi trường, nguồn, repo, ref, tệp Compose hoặc chuyển giữa RBAC Enforced và quyền cũ, hãy kiểm tra và lưu lại identity. Xoay PAT trên cùng Git Credential không đòi hỏi chọn lại tài khoản. Một khi Compose Up đã bắt đầu, thu hồi quyền không hủy thao tác Docker đang chạy.

**Khi nâng cấp.** Stack hiển thị `(legacy)` giữ nguyên hành vi cũ. Stack cũ có lịch chạy hoặc webhook vẫn bị chặn trong Enforced cho đến khi admin lưu Automatic với identity phù hợp. Lưu Manual để bảo đảm stack không tự chạy khi một Source dùng chung được bật polling sau này. Đổi từ Require approval sang Manual hoặc Automatic sẽ xóa yêu cầu CI đã ký, duyệt kép, promotion và bản xem trước đang chờ của stack đó. Không cần tắt lịch dùng chung. Nếu nhiều admin sửa đồng thời, tải lại trước khi lưu khi có lỗi 409.

### API cho quản trị viên

Đọc `GET /api/stacks/{id}/git/deployments` để lấy `Revision`, `Mode`, `IdentityOptions`, `IdentityValid`, `PollingInterval` và `WebhookEnabled`. `AutomationRestricted` mô tả chính sách chặn tác vụ không có danh tính của môi trường. Các trường về tài khoản được giới hạn cho admin. Ví dụ nội dung gửi tới `POST /api/stacks/{id}/git/review` sau khi kiểm tra quyền và chính sách đang áp dụng, thay ID và revision theo dữ liệu trả về.

```json
{"Action":"settings","Mode":"automatic","IdentityID":12,"Revision":3,"Enabled":false,"Paths":[],"Policy":{}}
```

Dùng `Mode` là `manual` hoặc `approval` và `IdentityID` bằng 0 khi không ủy quyền. Nếu truyền `Enabled`, giá trị phải khớp với việc chọn `approval`. `Policy: {}` xóa các yêu cầu duyệt nâng cao, vì vậy chỉ truyền khi muốn xóa hoặc chưa có cấu hình. Yêu cầu theo API cũ chỉ có `Enabled` vẫn áp dụng cho stack legacy. Sau khi chọn chế độ cụ thể, mọi thay đổi cần gửi `Mode` và `Revision`.

## Bật thử phê duyệt trên một stack Git

1. Chọn một stack Compose từ Git trên Docker Standalone qua Unix socket hoặc Portainer Agent thông thường. Dùng một file Compose, một container cho mỗi service. Chọn `build:` để build từ Dockerfile trong repo hoặc `image:` với tên hợp lệ như `nginx`, `nginx:latest` hoặc `ghcr.io/org/app:ci-42-1`. Có thể ghim bằng `@sha256:` nếu muốn. Nên khai báo healthcheck cho từng service. Dùng dữ liệu staging và xác nhận lần deploy đầu tiên đã thành công.
2. Vào **Workflows → tên workflow → Deployments** hoặc **Stacks → tên stack → Deployments**. Lịch sử cần quyền xem stack, môi trường và Git Source. Chỉ quản trị viên Portainer có quyền quản lý stack và truy cập nguồn mới được thay đổi thiết lập, xem trước hoặc duyệt.
3. Chọn **Deployment mode → Require approval**. Lịch chạy và webhook sẽ chỉ phát hiện thay đổi.
4. **Watched paths** nhận đường dẫn tương đối, phân cách bằng dấu phẩy, ví dụ `apps/backend, shared`. Để trống để xét cả repo. File Compose và .env liên quan luôn được xét. Với env_file, mounts hay đầu vào chia sẻ chưa phân giải, Portainer xét cả repo để tránh bỏ sót. Không hỗ trợ glob. Danh sách hiển thị tối đa 100 file.
5. **Check changes** lấy bản Git riêng, so sánh file, service và image với thư mục triển khai hiện tại. Không cập nhật hash và không chạy Compose. Hãy xem diff đầy đủ trong Git trước khi duyệt, đặc biệt với quyền container, mạng, volume, dữ liệu và biến môi trường.
6. **Approve and deploy** dùng ID một lần, có hiệu lực 15 phút. Bản xem trước mới thay thế bản cũ của cùng stack, trừ trường hợp giữ lượt duyệt đầu tiên ở Phase 5. Nếu nhánh hoặc cấu hình đổi, xem lại bản mới. Nhiều file Compose, include, extends, profiles, provider và cấu hình deploy hoặc scale chưa được hỗ trợ trong chế độ duyệt.

**Tag có thể thay đổi.** Docker Local và Agent đều chấp nhận image không có digest. Portainer cảnh báo khi xem trước vì registry có thể đổi nội dung của tag sau khi duyệt hoặc sau khi deploy staging. Nên đặt tag riêng cho từng lần build. Việc đẩy image mới lên cùng tag không làm thay đổi Git và không tự kích hoạt triển khai khi Git không có thay đổi.

Sau khi Compose hoàn tất, Portainer kiểm tra trong tối đa 90 giây. Với service dùng image có sẵn, tên image trong cấu hình container phải khớp với trường `image:` đã duyệt. Với service có `build:`, ID image của container phải khớp với kết quả build của lần deploy này. Nếu có healthcheck thì cần đạt healthy. Với service thiếu healthcheck, lịch sử ghi rõ chỉ xác nhận running. Lịch sử giữ tối đa 100 hoạt động gần nhất, mỗi trang 10 dòng. Kết quả thành công trước được giữ riêng.

**Khi lỗi**, kiểm tra dịch vụ và dữ liệu thực tế. Việc phục hồi thư mục cũ không hoàn tác các container hoặc volume đã thay đổi. Sau khi xử lý nguyên nhân, bấm **Check changes → Retry** nếu SHA vẫn khớp. Nếu Portainer bị ngắt giữa chừng, kiểm tra cả thư mục dự phòng `.previous-<id>` trước khi thử lại. Không tự động rollback dữ liệu hoặc chạy lại khi khởi động.

## Build trực tiếp từ Dockerfile khi cần duyệt

Chọn **Require approval** cho stack Git trên Docker Local hoặc Docker Agent. Có thể yêu cầu hai quản trị viên duyệt. Trong **Check changes**, mỗi service cần build hiện đường dẫn Dockerfile, build context theo gốc repo và tên image đầu ra nếu có. Bước xem trước không chạy build. Portainer xét toàn bộ repo để phát hiện cả thay đổi trong mã nguồn khi file Compose giữ nguyên.

Ví dụ với file Compose ở thư mục gốc của repo

```yaml
services:
  app:
    build: .
  worker:
    image: team/worker:dev
    build:
      context: ./worker
      dockerfile: Containerfile
      target: runtime
      args:
        MODE: production
  cache:
    image: redis:alpine
```

- Có thể chỉ giữ service `app` và đặt `Dockerfile` cạnh file Compose. Dockerfile dùng `FROM alpine:latest` hoặc image nền phù hợp. Không bắt buộc chỉ định digest.
- `context` tính từ thư mục chứa file Compose. `dockerfile` tính từ context, mặc định là `Dockerfile`. Dùng đường dẫn tương đối cố định, trỏ tới thư mục và file có sẵn trong cùng checkout. Mỗi service dùng một context. Chưa hỗ trợ context từ xa, đường dẫn qua biến, `dockerfile_inline`, `additional_contexts`, `build.ssh`, `build.secrets`, `cache_from` hoặc `cache_to` trong chế độ duyệt.
- Khi chọn **Approve and deploy**, Portainer kiểm tra lại commit và host Agent, kéo image có sẵn của `cache` rồi build `app` và `worker` qua [Compose build policy](../BUILD-POLICY.md) trên Docker host đích. Không cần đăng sẵn image lên registry. `image:` đi kèm `build:` là tag đầu ra, không dùng digest cho tag này. Docker vẫn có thể cần tải image nền.
- Rà soát Dockerfile, build args và `.dockerignore` trước khi duyệt. Bản xem trước không hiển thị giá trị build args. Tránh đưa bí mật vào build context. Nếu build lỗi trước khi Compose thay container, kiểm tra lỗi, sửa code hoặc cấu hình Docker rồi tạo bản xem trước mới.
- **Require a signed CI result** và **Promote from staging stack ID** xác minh danh sách image do CI phát hành. Các chính sách này vẫn yêu cầu image đã build sẵn, kể cả khi service có cả `image:` và `build:`.

## Phase 13 · Webhook và phê duyệt trên Agent

**Thiết lập theo từng stack.** Các stack dùng chung Git Source có thể chọn chế độ khác nhau. Lưu thay đổi thiết lập sẽ hủy bản xem trước đang chờ của stack đó.

**Docker Agent.** Dùng Agent kết nối trực tiếp tới Docker Standalone. Edge Agent, Kubernetes, Docker TCP trực tiếp và Swarm nằm ngoài phạm vi. Portainer Server thực hiện checkout, sau đó chạy Compose và kiểm tra dịch vụ qua Agent. Giao diện hiển thị **Docker Agent**. Mỗi lần bật duyệt, tạo bản xem trước hoặc duyệt cần Agent online. Portainer kiểm tra địa chỉ và ID Docker daemon khi duyệt, kiểm tra lại trước khi triển khai và đối chiếu daemon khi xác nhận dịch vụ. Nếu host thay đổi, kiểm tra host đích và tạo preview mới. Nếu mất kết nối trong khi Compose đang chạy, đối chiếu trạng thái thực tế trước khi thử lại. Vẫn đọc được lịch sử khi Agent offline.

**File ngoài Git.** Khi Automatic hoặc Approval cài checkout mới, file và thư mục chỉ có trong thư mục stack cũ (dữ liệu bind mount, file `.env` tự tạo) được chuyển sang checkout mới trước khi chạy Compose, và trả lại nếu deploy thất bại. File đã bị xoá hoặc đổi tên trong Git thì không được chuyển, nếu nội dung vẫn đúng như Git đã ghi; file đã sửa trên máy được giữ, và thư mục (kể cả khi đã rỗng) cũng được giữ vì container có thể đang mount. Auto update theo chu kỳ hoặc webhook cũng xoá các file này. Để biết file nào thuộc về Git, Portainer tải lại commit đang triển khai, nên server Git phải còn commit đó. Nếu không đọc được, mọi file được giữ và lịch sử Automatic hoặc Approval ghi `Files removed from Git may remain in the stack folder`; những file đó không được xét lại ở lần deploy sau. Repo Azure DevOps luôn thuộc trường hợp này. File còn sót từ các lần deploy trước bản này không được tự xoá: chạy **Pull and redeploy** một lần để thay toàn bộ thư mục. Preview vẫn ghi file riêng của bạn là `deleted` dù chúng được giữ. Symlink tên `.env` hoặc `stack.env` ở thư mục mà Git cũng có thì không được chuyển; symlink nằm trong thư mục chỉ có trên máy (dữ liệu bind mount) được giữ nguyên. **Pull and redeploy** thủ công vẫn thay toàn bộ thư mục.

**Bind mount và rollback.** Automatic và Approval tạo lại các service gắn file hoặc thư mục trong checkout, kể cả khi cấu hình của service không đổi. Trước khi thay thư mục, Portainer ghi nhận Docker daemon, ID container và đường dẫn bind mount, bao gồm cả container đã dừng. Nếu không đọc được danh sách này, Portainer dừng trước khi thay checkout. Khi có lỗi sau Compose Up, Portainer khôi phục thư mục stack cũ. Container mới có thể vẫn chạy và ghi vào thư mục `<stack>.failed-<id>`. Nếu tắt **Prune**, container của service đã bỏ khỏi Compose cũng có thể tiếp tục dùng thư mục `<stack>.previous-<id>`. Việc khôi phục thư mục không tự khôi phục phiên bản container.

**Phục hồi dữ liệu.** Sau lần deploy thành công, Portainer kiểm tra lại ID container trên cùng Docker daemon. Khi container cũ vẫn tồn tại, kể cả đã dừng, Portainer giữ thư mục liên quan. Khi container đó đã bị xóa, Portainer đối chiếu nội dung với Git và chỉ hợp nhất file dữ liệu mới trong đường dẫn bind nếu đích chưa tồn tại. Bước này chạy sau khi Compose đã khởi động service. File trùng tên có nội dung khác, file Git bị ứng dụng sửa và các file không thể xác minh được giữ để kiểm tra thủ công. Portainer không tự hợp nhất symlink, `.env` hoặc `stack.env` từ dữ liệu ghi muộn.

Khi lịch sử deploy có cảnh báo **Check retained bind mount data**, kiểm tra đường dẫn ghi trong cảnh báo và log của Portainer Server. Giữ file `.mounts.json` cạnh thư mục để Portainer có thể kiểm tra ở lần triển khai sau. Thư mục từ phiên bản cũ thiếu thông tin mount, thư mục cần xử lý xung đột hoặc có bản ghi `.manual` cần được đối chiếu thủ công. Sao lưu cả hai bản và xác nhận không còn container nào dùng thư mục trước khi dọn. Các bản giữ lại chiếm dung lượng cho tới khi được xử lý, kể cả sau khi xóa stack. Với cơ sở dữ liệu cần trạng thái nhất quán ngay khi khởi động, nên dùng named volume hoặc bind mount bên ngoài checkout Git.

**Webhook stack.** Gửi POST dạng JSON với trường `ref` như `refs/heads/main`. Khi có nhánh theo dõi rõ ràng, một push sang nhánh khác được ghi `skipped` với lý do `Push to another branch` trước khi tải Git. Portainer chỉ checkout ref từ Git Source của stack. Với tag, trigger thủ công, payload không giải được ref hoặc JSON trên 1 MiB, Portainer tiếp tục kiểm tra nguồn như trước. Phản hồi thành công khi nhận webhook chưa xác nhận deploy thành công.

Khi một lượt đang xử lý, Portainer bỏ qua bản gửi lại trùng ID của lượt đang chạy hoặc đang chờ, dựa vào `X-GitHub-Delivery`, `X-Gitlab-Event-UUID` hoặc `X-Gitlab-Webhook-UUID`. Các push tiếp theo của cùng stack được gộp thành tối đa một lượt chờ kiểm tra đầu nhánh mới nhất. Hàng đợi nằm trong bộ nhớ của một Portainer Server. Sau khi hoàn tất hoặc khởi động lại, webhook cùng ID có thể được kiểm tra lại. Kiểm tra lịch sử nếu có gián đoạn, nhất là khi dùng Force redeployment.

### Kiểm tra trên môi trường thử

1. Dùng hai Git stack A và B trên cùng Agent. Bật duyệt ở A và giữ mặc định ở B. Gửi webhook của nhánh khác, kiểm tra lý do bỏ qua trong **Deployments**.
2. Push vào nhánh chính và gửi webhook cho cả hai. A chỉ phát hiện thay đổi. B cập nhật nếu được phép. Kiểm tra SHA đang chạy trên từng stack.
3. Mở bản xem trước A, tạo commit mới rồi thử duyệt bản cũ. Yêu cầu phải bị từ chối. Xem lại và duyệt bản mới, xác nhận kết quả healthcheck. Một ID đã dùng không triển khai được lần thứ hai.
4. Dừng Agent thử nghiệm và kiểm tra việc chặn xem trước trong khi lịch sử vẫn đọc được. Kết nối lại và kiểm tra **Check changes**.

## GitHub Actions và GHCR cho repo ứng dụng

[staging.yml](staging.yml) là mẫu cho repo ứng dụng có nhánh main, lệnh `make test`, Dockerfile ở thư mục gốc và một service tên `app`. Workflow này nằm ngoài thư mục workflow của Portainer. Chỉ bật ở repo staging sau khi rà soát quyền Actions của tổ chức.

- Đặt mẫu vào `.github/workflows/staging.yml` của ứng dụng. Chép [pin.py](pin.py) vào `deploy/staging/` cạnh file `compose.yaml` do CI quản lý. Script dùng PyYAML để ghi lại toàn bộ file và có thể làm mất chú thích. Tránh dùng với YAML có tag tùy chỉnh.
- Job test chạy trước khi build. Job publish đẩy image lên GHCR với tag `ci-<run ID>-<attempt>` và trả về tên image kèm tag. Nếu dùng workflow cũ, `pin.py` vẫn chấp nhận `DIGEST` dạng `sha256:` kèm 64 ký tự hex. Có thể bỏ biến này khi `IMAGE` đã chứa tag. Job propose chỉ cập nhật file staging qua PR. Cần cho phép Actions tạo PR. Kiểm tra quy tắc branch protection vì PR tạo bởi GITHUB_TOKEN có thể không kích hoạt workflow tiếp theo. Hủy PR đã lỗi thời khi có bản mới.
- Cấu hình Git Source đọc nhánh main, đường dẫn `deploy/staging/compose.yaml`. Với package riêng tư, cấp quyền kéo image qua registry hiện có. Portainer không cần quyền ghi Git. Merge PR chỉ cập nhật cấu hình mong muốn. Bước duyệt trong Portainer vẫn bắt buộc khi bật.
- Trường Compose `x-portainer-ci` chứa `repository`, `commit` và `run` ở dạng chuỗi. Portainer hiển thị SHA ứng dụng và liên kết GitHub Actions riêng với SHA cấu hình. Với cấu hình mặc định, đây là thông tin do repo khai báo. Bật kiểm tra chữ ký để yêu cầu bằng chứng của CI.

## Phase 4 — Xác minh bản build đã ký

Trong **Deployment mode**, chọn **Require approval** và **Require a signed CI result**. Cấu hình tên repo ứng dụng như `org/app`, workflow như `.github/workflows/staging.yml@refs/heads/main` và khóa công khai Ed25519 dạng raw 32 byte mã hóa base64. Không đưa khóa riêng vào Portainer, Compose hay Git.

Mẫu workflow đọc khóa ký riêng dạng raw 32 byte mã hóa base64 từ Actions secret `CI_SIGNING_KEY` trong bước ghi thông tin image. Giới hạn khóa cho workflow tin cậy, bảo vệ nhánh main và kiểm soát thay đổi đối với cả workflow lẫn script ký. Mẫu cho phép tạo PR không có chữ ký khi chưa cấu hình khóa. Stack bật kiểm tra sẽ chặn bản đó.

Chữ ký bao phủ repo ứng dụng, workflow kèm nhánh, SHA ứng dụng, ID lần chạy, kết quả `success` và danh sách `service=image` đã sắp xếp. Giá trị image phải giữ nguyên như trong Compose, gồm cả tag hoặc digest nếu có. Với tag, chữ ký chỉ xác nhận tên và tag đã ký. Để xác nhận cùng nội dung image qua các môi trường, hãy dùng digest. Portainer tự tính lại danh sách từ Compose khi xem trước và khi duyệt. Mẫu Python chỉ ký một service `app`. Nếu nhiều service, CI phải kiểm tra tất cả image trước khi ký theo cùng định dạng.

**Giới hạn tin cậy.** Portainer xác minh chữ ký của hệ thống CI mà quản trị viên đã chọn. Portainer không truy vấn GitHub để đối chiếu trạng thái hiện thời của workflow hoặc xác minh danh tính người ký bằng OIDC. Chữ ký không bao phủ các biến, mount và lệnh của container. Luôn duyệt diff cấu hình Git riêng. Một bản build đã ký trước đó có thể được đề xuất lại.

## Phase 5 — Hai người duyệt

Bật **Require two different administrators** trên stack đích. Quản trị viên thứ nhất chọn **Check changes → Give first approval**. Người thứ hai đăng nhập bằng tài khoản riêng, chọn **Check changes** rồi chọn **Approve and deploy** hoặc **Reject**. Tài khoản đã duyệt lần đầu không thể duyệt lần cuối. Cả hai phải còn quyền admin khi triển khai. Hệ thống lưu tên hai người trong lịch sử. Việc chọn **Reject** hủy ID, không tác động lên dịch vụ đang chạy.

Thời hạn 15 phút tính từ lúc tạo preview. Người thứ hai xem lại cùng phiên bản sau lần duyệt đầu sẽ giữ nguyên ID và thời hạn. Đổi SHA, cấu hình stack, chính sách hoặc lần deploy staging sẽ yêu cầu duyệt lại. Retry cũng cần đủ hai lượt. Quy tắc này áp dụng cho deploy. Quản trị viên Portainer vẫn có thể đổi chính sách riêng lẻ, thao tác đó được ghi vào lịch sử và hủy preview đang chờ.

## Phase 6 — Promotion qua Git

Tạo hai stack Git Compose riêng, cùng một môi trường Docker Standalone qua Local hoặc Agent. Chọn cấu hình riêng cho từng stack, ví dụ `deploy/staging/compose.yaml` và `deploy/production/compose.yaml`. Chọn đúng thư mục theo dõi, tách port, network và dữ liệu. Cấu hình hai stack cùng repo ứng dụng, workflow và khóa công khai. Để trống **Promote from staging stack ID** trên staging. Điền ID của staging vào trường này trên stack đích. Không hỗ trợ chuỗi nhiều cấp hay nhiều Docker host.

1. Merge PR staging. Duyệt và triển khai staging thành công bằng quy trình kiểm tra chữ ký.
2. Trong repo cấu hình, chạy `python3 promote.py deploy/staging/compose.yaml deploy/production/compose.yaml` bằng [promote.py](promote.py). Script chép image và metadata CI vào file đích, giữ cấu hình riêng của môi trường. Cũng như pin.py, nó ghi lại YAML và có thể làm mất chú thích. Xem lại thay đổi, mở và merge PR theo quy trình của repo.
3. Mở **Deployments** của stack đích. Bản xem trước phải hiện **Signature verified** và mã lần triển khai staging phù hợp. Duyệt theo quy tắc của stack đích.

Portainer đối chiếu bản build đã ký với lần staging thành công mới nhất. Nếu staging đang bận, đã dừng, lần thử sau đó lỗi, hoặc CI run khác dù image giống nhau, deployment bị chặn. Kiểm tra này dựa trên lịch sử Portainer và trạng thái stack. Nó không đo liên tục healthcheck hoặc phát hiện mọi thay đổi trực tiếp trên Docker. Khi khôi phục qua Git revert, đưa bản tương ứng qua staging trước rồi duyệt lại. Không tự rollback volume hoặc database.

## Kiểm thử mẫu

Các script Python cần PyYAML và cryptography. Từ thư mục gốc Portainer, chạy `python3 -B -m unittest discover -s deploy/standalone/gitops -v`. Kiểm thử dùng khóa tạm trong bộ nhớ, không cần truy cập registry hay GitHub.

## API

| Phương thức | Đường dẫn | Dữ liệu |
|---|---|---|
| GET | `/api/stacks/{id}/deployments?offset=0` | Lịch sử Compose, trạng thái, `CanRedeploy` và `Version` hiện tại |
| POST | `/api/stacks/{id}/redeploy` | Gửi `{"Version":"<Version từ GET>"}`. HTTP 202 xác nhận tiếp nhận. Theo dõi ID sự kiện trong lịch sử để biết kết quả. HTTP 409 yêu cầu kiểm tra host hoặc tải lại trạng thái. |
| GET | `/api/stacks/{id}/git/deployments?offset=0` | Lịch sử, SHA gần nhất, trạng thái và quyền thao tác |
| POST | `/api/stacks/{id}/git/review` | `{"Action":"settings","Enabled":true,"Paths":["apps/backend"]}` |
| POST | Cùng đường dẫn | `{"Action":"preview"}` |
| POST | Cùng đường dẫn | `{"Action":"approve","ID":"<id>"}` hoặc `{"Action":"retry","ID":"<id>"}` |
| POST | Cùng đường dẫn | `{"Action":"endorse","ID":"<id>"}` hoặc `{"Action":"reject","ID":"<id>"}` |

Khi có chính sách nâng cao, gửi kèm đối tượng `Policy` trong yêu cầu settings. Ví dụ bên dưới dành cho stack đích, thay khóa và ID bằng thông tin thực tế. Gửi `Policy: {}` để xóa các yêu cầu nâng cao. Kiểm tra `Policy` hiện tại qua GET trước khi chỉnh sửa.

```json
{
  "Action": "settings",
  "Enabled": true,
  "Paths": ["deploy/production"],
  "Policy": {
    "DualApproval": true,
    "Repository": "org/app",
    "Workflow": ".github/workflows/staging.yml@refs/heads/main",
    "PublicKey": "<base64-public-key>",
    "PromoteFrom": 2
  }
}
```

HTTP 409 yêu cầu kiểm tra lại trạng thái và tạo preview mới. HTTP 403 yêu cầu kiểm tra quyền truy cập. Sau khi mất kết nối trong lúc deploy, đọc lại lịch sử để xác nhận kết quả trước khi gửi thao tác khác.
