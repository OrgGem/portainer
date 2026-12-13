# Triển khai Git Compose có phê duyệt

## Bật thử trên một stack

1. Chọn một stack Compose từ Git trên Docker Standalone qua Unix socket. Dùng một file Compose, một container cho mỗi service, image đã build và ghim bằng `@sha256:` kèm 64 ký tự hex. Nên khai báo healthcheck cho từng service. Dùng dữ liệu staging và xác nhận lần deploy đầu tiên đã thành công.
2. Vào **Workflows → tên workflow → Deployments** hoặc **Stacks → tên stack → Deployments**. Lịch sử cần quyền xem stack, môi trường và Git Source. Chỉ quản trị viên Portainer có quyền quản lý stack và truy cập nguồn mới được thay đổi thiết lập, xem trước hoặc duyệt.
3. Bật **Review settings → Require manual approval**. Tính năng mặc định tắt. Lịch chạy và webhook chỉ phát hiện thay đổi khi bật. Tắt các lịch cập nhật của stack và Git Source cùng webhook trước khi bỏ yêu cầu duyệt.
4. **Watched paths** nhận đường dẫn tương đối, phân cách bằng dấu phẩy, ví dụ `apps/backend, shared`. Để trống để xét cả repo. File Compose và .env liên quan luôn được xét. Với env_file, mounts hay đầu vào chia sẻ chưa phân giải, Portainer xét cả repo để tránh bỏ sót. Không hỗ trợ glob. Danh sách hiển thị tối đa 100 file.
5. **Check changes** lấy bản Git riêng, so sánh file, service và image với thư mục triển khai hiện tại. Không cập nhật hash và không chạy Compose. Hãy xem diff đầy đủ trong Git trước khi duyệt, đặc biệt với quyền container, mạng, volume, dữ liệu và biến môi trường.
6. **Approve and deploy** dùng ID một lần, có hiệu lực 15 phút. Bản xem trước mới thay thế bản cũ của cùng stack, trừ trường hợp giữ lượt duyệt đầu tiên ở Phase 5. Nếu nhánh hoặc cấu hình đổi, xem lại bản mới. Build tại host, image dùng tag đơn thuần, nhiều file Compose, include, extends, profiles, provider và cấu hình deploy hoặc scale chưa được hỗ trợ trong chế độ duyệt.

Sau khi Compose hoàn tất, Portainer kiểm tra trong tối đa 90 giây. Service phải chạy đúng image đã ghim. Nếu có healthcheck thì cần đạt healthy. Với service thiếu healthcheck, lịch sử ghi rõ chỉ xác nhận running. Lịch sử giữ tối đa 100 hoạt động gần nhất, mỗi trang 10 dòng. Kết quả thành công trước được giữ riêng.

**Khi lỗi**, kiểm tra dịch vụ và dữ liệu thực tế. Việc phục hồi thư mục cũ không hoàn tác các container hoặc volume đã thay đổi. Sau khi xử lý nguyên nhân, bấm **Check changes → Retry** nếu SHA vẫn khớp. Nếu Portainer bị ngắt giữa chừng, kiểm tra cả thư mục dự phòng `.previous-<id>` trước khi thử lại. Không tự động rollback dữ liệu hoặc chạy lại khi khởi động.

## GitHub Actions và GHCR cho repo ứng dụng

[staging.yml](staging.yml) là mẫu cho repo ứng dụng có nhánh main, lệnh `make test`, Dockerfile ở thư mục gốc và một service tên `app`. Workflow này nằm ngoài thư mục workflow của Portainer. Chỉ bật ở repo staging sau khi rà soát quyền Actions của tổ chức.

- Đặt mẫu vào `.github/workflows/staging.yml` của ứng dụng. Chép [pin.py](pin.py) vào `deploy/staging/` cạnh file `compose.yaml` do CI quản lý. Script dùng PyYAML để ghi lại toàn bộ file và có thể làm mất chú thích. Tránh dùng với YAML có tag tùy chỉnh.
- Job test chạy trước khi build. Job publish đẩy image lên GHCR và trả digest. Job propose chỉ cập nhật file staging qua PR. Cần cho phép Actions tạo PR. Kiểm tra quy tắc branch protection vì PR tạo bởi GITHUB_TOKEN có thể không kích hoạt workflow tiếp theo. Hủy PR đã lỗi thời khi có bản mới.
- Cấu hình Git Source đọc nhánh main, đường dẫn `deploy/staging/compose.yaml`. Với package riêng tư, cấp quyền kéo image qua registry hiện có. Portainer không cần quyền ghi Git. Merge PR chỉ cập nhật cấu hình mong muốn. Bước duyệt trong Portainer vẫn bắt buộc khi bật.
- Trường Compose `x-portainer-ci` chứa `repository`, `commit` và `run` ở dạng chuỗi. Portainer hiển thị SHA ứng dụng và liên kết GitHub Actions riêng với SHA cấu hình. Với cấu hình mặc định, đây là thông tin do repo khai báo. Bật kiểm tra chữ ký để yêu cầu bằng chứng của CI.

## Phase 4 — Xác minh bản build đã ký

Trong **Review settings**, bật **Require manual approval** và **Require a signed CI result**. Cấu hình tên repo ứng dụng như `org/app`, workflow như `.github/workflows/staging.yml@refs/heads/main` và khóa công khai Ed25519 dạng raw 32 byte mã hóa base64. Không đưa khóa riêng vào Portainer, Compose hay Git.

Mẫu workflow đọc khóa ký riêng dạng raw 32 byte mã hóa base64 từ Actions secret `CI_SIGNING_KEY` trong bước ghi digest. Giới hạn khóa cho workflow tin cậy, bảo vệ nhánh main và kiểm soát thay đổi đối với cả workflow lẫn script ký. Mẫu cho phép tạo PR không có chữ ký khi chưa cấu hình khóa. Stack bật kiểm tra sẽ chặn bản đó.

Chữ ký bao phủ repo ứng dụng, workflow kèm nhánh, SHA ứng dụng, ID lần chạy, kết quả `success` và danh sách `service=image@sha256:…` đã sắp xếp. Portainer tự tính lại danh sách từ Compose khi xem trước và khi duyệt. Mẫu Python chỉ ký một service `app`. Nếu nhiều service, CI phải kiểm tra tất cả image trước khi ký theo cùng định dạng.

**Giới hạn tin cậy.** Portainer xác minh chữ ký của hệ thống CI mà quản trị viên đã chọn. Portainer không truy vấn GitHub để đối chiếu trạng thái hiện thời của workflow hoặc xác minh danh tính người ký bằng OIDC. Chữ ký không bao phủ các biến, mount và lệnh của container. Luôn duyệt diff cấu hình Git riêng. Một bản build đã ký trước đó có thể được đề xuất lại.

## Phase 5 — Hai người duyệt

Bật **Require two different administrators** trên stack đích. Quản trị viên thứ nhất chọn **Check changes → Give first approval**. Người thứ hai đăng nhập bằng tài khoản riêng, chọn **Check changes** rồi chọn **Approve and deploy** hoặc **Reject**. Tài khoản đã duyệt lần đầu không thể duyệt lần cuối. Cả hai phải còn quyền admin khi triển khai. Hệ thống lưu tên hai người trong lịch sử. Việc chọn **Reject** hủy ID, không tác động lên dịch vụ đang chạy.

Thời hạn 15 phút tính từ lúc tạo preview. Người thứ hai xem lại cùng phiên bản sau lần duyệt đầu sẽ giữ nguyên ID và thời hạn. Đổi SHA, cấu hình stack, chính sách hoặc lần deploy staging sẽ yêu cầu duyệt lại. Retry cũng cần đủ hai lượt. Quy tắc này áp dụng cho deploy. Quản trị viên Portainer vẫn có thể đổi chính sách riêng lẻ, thao tác đó được ghi vào lịch sử và hủy preview đang chờ.

## Phase 6 — Promotion qua Git

Tạo hai stack Git Compose riêng, cùng Docker Standalone local. Chọn cấu hình riêng cho từng stack, ví dụ `deploy/staging/compose.yaml` và `deploy/production/compose.yaml`. Chọn đúng thư mục theo dõi, tách port, network và dữ liệu. Cấu hình hai stack cùng repo ứng dụng, workflow và khóa công khai. Để trống **Promote from staging stack ID** trên staging. Điền ID của staging vào trường này trên stack đích. Không hỗ trợ chuỗi nhiều cấp hay nhiều Docker host.

1. Merge PR staging. Duyệt và triển khai staging thành công bằng quy trình kiểm tra chữ ký.
2. Trong repo cấu hình, chạy `python3 promote.py deploy/staging/compose.yaml deploy/production/compose.yaml` bằng [promote.py](promote.py). Script chép image và metadata CI vào file đích, giữ cấu hình riêng của môi trường. Cũng như pin.py, nó ghi lại YAML và có thể làm mất chú thích. Xem lại thay đổi, mở và merge PR theo quy trình của repo.
3. Mở **Deployments** của stack đích. Bản xem trước phải hiện **Signature verified** và mã lần triển khai staging phù hợp. Duyệt theo quy tắc của stack đích.

Portainer đối chiếu bản build đã ký với lần staging thành công mới nhất. Nếu staging đang bận, đã dừng, lần thử sau đó lỗi, hoặc CI run khác dù image giống nhau, deployment bị chặn. Kiểm tra này dựa trên lịch sử Portainer và trạng thái stack. Nó không đo liên tục healthcheck hoặc phát hiện mọi thay đổi trực tiếp trên Docker. Khi khôi phục qua Git revert, đưa bản tương ứng qua staging trước rồi duyệt lại. Không tự rollback volume hoặc database.

## Kiểm thử mẫu

Các script Python cần PyYAML và cryptography. Từ thư mục gốc Portainer, chạy `python3 -B -m unittest discover -s deploy/standalone/gitops -v`. Kiểm thử dùng khóa tạm trong bộ nhớ, không cần truy cập registry hay GitHub.

## API

| Phương thức | Đường dẫn | Dữ liệu |
|---|---|---|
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
