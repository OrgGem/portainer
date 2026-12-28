# Advanced Audit Logs

Portainer Admin mở **Administration → Logs → Activity → Audit settings**. Có thể mở cùng cấu hình từ **Authentication**. Nhật ký thuộc một Portainer Server và bao gồm thao tác gửi tới Docker Local và Docker Agent. Không phải cài dịch vụ audit trong Agent. Quyền xem, cấu hình, xuất và phát lại đều được kiểm tra trên Server. Các role trong environment không được đọc lịch sử toàn hệ thống.

## Bật và xem

1. Xem dung lượng trống của phân vùng chứa `/data/logs` và lập phương án sao lưu độc lập. Mặc định chưa ghi Activity nâng cao và chưa gửi Vector. Authentication tiếp tục ghi như trước.
2. Trong **Capture**, chọn **Record administrative activity** và nhóm cần theo dõi. Bắt đầu với các nhóm thay đổi trạng thái. Nhóm đọc nhạy cảm là tùy chọn và có thể sinh thêm nhiều sự kiện.
3. Trong **Retention**, thiết lập thời hạn riêng cho Authentication và Activity, quota và khoảng trống tối thiểu trên đĩa. Nếu giảm thời hạn hoặc quota, kiểm tra **Preview cleanup** và xác nhận. Không xác nhận khi chưa hiểu tác động tới bản ghi chưa gửi.
4. Lưu cấu hình. Kiểm tra trạng thái ghi, thực hiện một thao tác trên tài nguyên thử, sau đó nhấn **Refresh**. Tự làm mới chờ ít nhất 30 giây sau yêu cầu trước. Mỗi truy vấn tối đa 31 ngày. Thu hẹp khoảng lọc hoặc chuyển trang nếu kết quả mới chỉ được quét một phần.
5. Dùng **Inspect** để xem tác nhân, thay đổi được phép lưu và dữ liệu JSON an toàn. Tìm theo correlation ID để nối các bước của lượt GitOps. Trạng thái accepted chỉ xác nhận tiếp nhận, unknown có nghĩa chưa đủ thông tin kết luận. Khi mất kết nối trong lúc thao tác, đối chiếu trạng thái thực trước khi chạy lại.

**Legacy stack history** dùng dữ liệu có sẵn trên các stack còn tồn tại. Không tự gán người thực hiện hoặc nhập lịch sử cũ vào Activity. Xóa stack không xóa các sự kiện đã ghi vào kho mới. Thao tác ngoài Portainer như chạy trực tiếp Docker CLI không thuộc phạm vi thu thập. Không ghi lệnh console, từng dòng log, nội dung file, credential, biến môi trường hoặc request body. Tên tài nguyên, người dùng và địa chỉ IP vẫn có thể là thông tin nhạy cảm. Không đặt bí mật vào tên tài nguyên.

## Ai có quyền thao tác

| Tác nhân | Xem lịch sử và xuất CSV | Cấu hình, thử kết nối và phát lại |
|---|---|---|
| Portainer Admin hoặc API token có quyền tương ứng | Cả hai kho trên Server | Có, kiểm tra quyền tại mỗi yêu cầu |
| Quản trị environment, role tùy chỉnh hoặc user thường | Không | Không |
| Agent và collector | Không truy vấn được kho qua kết nối Agent | Chỉ receiver đã cấu hình nhận được các sự kiện phù hợp phạm vi |

Quyền mở log của container độc lập với quyền truy cập audit. Thử bằng tài khoản không phải Portainer Admin phải bị từ chối cả khi gọi trực tiếp API. Cấu hình và thao tác cần xác nhận sử dụng phiên bản hiện tại. Khi có xung đột, tải lại và kiểm tra tác động mới trước khi tiếp tục.

## Tra cứu sự kiện v1

| Nhóm | Ví dụ sự kiện | Dữ liệu dùng để đối chiếu |
|---|---|---|
| Authentication | `login`, `logout` | Người dùng, phương thức, IP, mã HTTP và kết quả xác thực |
| Quyền và cấu hình | `team.create`, `rbac.change`, `settings.update`, `audit.settings.update` | Actor, loại đối tượng, ID và các thay đổi được phép ghi |
| Stack, GitOps và build | `stack.create`, `deployment.review`, `build.capacity`, `build.run`, `deployment.run` | Environment, stack, run, correlation ID, người khởi tạo, người duyệt và danh tính thực thi khi xác định được |
| Bảo vệ host | `resource_policy.update`, `container.limits.update`, `container.limits.rollback` | Host, revision và thay đổi giới hạn. Thay đổi cấu hình Observe Only không có nghĩa Docker đã áp giới hạn |
| Container, volume và network | `container.start`, `container.exec.start.open`, `volume.create`, `network.connect` | Environment và tài nguyên đích. Mở phiên console thành công không xác nhận kết quả lệnh |
| Git và dịch vụ hạ tầng | `git_credential.assign`, `git_source.access`, `vector.change`, `haproxy.change` | ID hoặc loại đích và kết quả. Xác minh revision tại trang vận hành tương ứng |
| Đọc nhạy cảm, tùy chọn | `stack.download`, `container.logs`, `log.search` | Lượt truy cập, không lưu dữ liệu trả về |

Lọc theo `correlationId` để theo một chuỗi triển khai qua nhiều bước. Một lượt GitOps có thể có nhiều sự kiện chờ, được tiếp nhận và thực thi. Dùng `id` để loại bản sao khi nhận lại cùng sự kiện. Trường không có trong bản ghi có thể chưa xác định được ở thời điểm ghi. Ví dụ, yêu cầu tạo container có thể chưa có Docker ID. Khi hai environment trỏ cùng một daemon, environment cho biết đường gọi vào Portainer.

## Lưu trữ và hiệu năng

- Cấu hình nằm tại bucket `advancedAudit` trong DB chính. Bản ghi Activity nằm riêng ở `/data/logs/audit`. Authentication giữ JSONL theo ngày tại `/data/logs/authentication`. Server là writer duy nhất. Không cho hai Server dùng chung thư mục dữ liệu. Dùng volume trên ổ cục bộ có hỗ trợ đồng bộ ghi và khóa file.
- Activity ghi theo lô tối đa 64 bản ghi hoặc 250 ms. Hàng đợi có giới hạn 2.048 sự kiện và 4 MiB dữ liệu. Dành dung lượng cho thay đổi bảo mật, cấu hình và bảo vệ host. Mỗi sự kiện tối đa 4 KiB. Khi lưu trữ bị nghẽn, việc quản trị host vẫn tiếp tục. Đọc cảnh báo về sự kiện bị bỏ hoặc khoảng dữ liệu có thể thiếu.
- Quota Activity ban đầu là 1.024 MiB, riêng từng kho giữ 30 ngày UTC, có thể chọn 1–365 ngày. Dọn file Activity theo ngày hoặc dung lượng, bao gồm chỉ mục và phần dự phòng khi ghi. Trần dung lượng có thể rút ngắn thời hạn thực giữ. Không xóa file ngoài phạm vi kho. Authentication, CSV tạm và buffer Vector cần tính dung lượng riêng. Để giới hạn vật lý, dùng filesystem có quota độc lập.
- Audit nâng cao giữ trống mức lớn hơn giữa 5% phân vùng và 1 GiB, hoặc ngưỡng cao hơn do admin đặt. Nhật ký đăng nhập không theo ngưỡng này: nó chỉ ngừng ghi khi đĩa còn dưới 64 MiB và Server ghi cảnh báo vào log. Dừng ghi kho gặp sự cố khi thiếu chỗ và kiểm tra trạng thái trước khi tiếp tục. Tính dung lượng theo tốc độ hoạt động thực, bao gồm chỉ mục. Với 1,5 KiB mỗi sự kiện, 1 sự kiện/giây trong 30 ngày cần khoảng 3,71 GiB trước phần dự phòng.
- Tối đa hai truy vấn audit đồng thời, một tác vụ xuất CSV, 50.000 dòng và 50 MiB cho CSV mới. API Authentication cũ giới hạn các lần xuất lớn ở 50.000 dòng. Lọc theo thời gian hoặc dùng API có cursor cho dữ liệu lớn. Khi có cảnh báo nguồn thiếu hoặc snapshot hết hiệu lực, làm mới trang và chọn lại khoảng thời gian.
- Authentication giữ cơ chế lấy mẫu lỗi 429 toàn Server mỗi 10 giây. Bộ đếm các lần bị lược bỏ nằm trên mẫu kế tiếp. Không dùng số dòng để đếm toàn bộ lần đăng nhập bị giới hạn.

- Yêu cầu không đăng nhập bị từ chối (thiếu hoặc sai token, webhook không tồn tại) chỉ được ghi mẫu: 10 bản ghi đầu, sau đó tối đa một bản ghi mỗi phút cho toàn Server. Bản ghi kế tiếp có `similarRequestsSkipped` là số yêu cầu đã bỏ qua. Yêu cầu của người dùng đã đăng nhập và yêu cầu ẩn danh thành công vẫn được ghi đầy đủ.
- Cảnh báo thiếu dữ liệu gắn với khoảng thời gian xảy ra sự cố và chỉ chặn xuất CSV khi khoảng lọc chạm vào khoảng đó. Cảnh báo tự hết khi ngày tương ứng ra khỏi thời hạn giữ. `docker stop`, `SIGTERM` hoặc `Ctrl+C` đóng journal đúng cách. `kill -9`, hết bộ nhớ hoặc mất điện vẫn được báo là có thể thiếu dữ liệu. Lần khởi động đầu tiên sau khi nâng cấp từ bản chưa xử lý tín hiệu dừng cũng bị báo một lần.

## Chuyển tiếp và sự cố

Xem [hướng dẫn Vector, xác thực mTLS, Elasticsearch, Loki và S3](audit-vector/README.md). Tối đa hai đích. Từng đích cần profile tin cậy cấu hình trước trên Server. Thử kết nối chỉ sử dụng dữ liệu tổng hợp. Không bật gửi diện rộng trước khi xác minh phạm vi và quyền tại đích. Managed và External cần receiver riêng cùng đăng ký collector hợp lệ, không thay cấu hình ứng dụng. Không có thao tác tự mở cổng, mount Docker socket hoặc truyền toàn bộ audit tới các Agent.

Khi sink chậm hoặc mất kết nối, theo dõi trạng thái, lần xác nhận và độ trễ. Hết hạn lưu cục bộ có thể mất bản ghi đang chờ. Dừng replay trước nếu host tăng tải. Không coi ACK của receiver là xác nhận dữ liệu đã lưu vĩnh viễn ở đích. Retry hoặc replay có thể tạo bản sao. Đối chiếu ID thay vì cộng số lần gửi. Thiết lập ILM, Loki retention hoặc S3 Lifecycle tại đích.

Khi báo thiếu dữ liệu hoặc file lỗi, giữ bản sao nhất quán của cả hai kho và checkpoint trước khi xử lý. Không tự sửa DB đang mở hoặc xóa file để làm mất cảnh báo. Nếu không đọc được trạng thái journal, dừng ghi để tránh trùng sequence. Kiểm tra quyền, I/O, ổ đĩa và log chẩn đoán của Server. Các bản ghi chưa flush có thể mất khi dừng đột ngột. Nhật ký không chống sửa đổi bởi quản trị viên host.

## Nâng cấp và quay lại

Backup Portainer thông thường không chứa thư mục logs. Dùng snapshot nhất quán khi Server đã dừng hoặc lưu bản sao ngoài qua Vector. Không dùng chung checkpoint giữa các bản sao Server. Khi quay lại phiên bản cũ, tạm dừng forwarding, kiểm tra số chưa gửi, dừng capture, lưu cả file và DB riêng trước khi hạ phiên bản. Phiên bản cũ có thể tự xóa các file Authentication quá 30 ngày ngay khi khởi động.

## Kiểm tra

```sh
go test -race -p 2 ./api/audit/... ./api/authlog
go test -p 2 ./api/http/handler/useractivity ./api/gitops/runs ./api/docker/adaptive
pnpm exec vitest run app/react/portainer/logs
pnpm typecheck
```

Chạy thử truy vấn một triệu sự kiện trên máy thử riêng có dung lượng trống và giới hạn CPU phù hợp. Dữ liệu nhân tạo dùng `t.TempDir` và không kết nối tới các container đang chạy. Kiểm tra receiver theo tài liệu Vector trước khi áp dụng cho môi trường vận hành.

```sh
PORTAINER_AUDIT_LOAD_TEST=1 go test -count=1 -timeout=45m -run '^TestAudit(MillionRows|Burst)$' -v ./api/audit
```

Kiểm tra nâng cấp, hạ về bản cũ và nâng cấp lại bằng hai binary Server đã build. Bài thử dùng DB tạm, chỉ lắng nghe trên loopback, không truyền Docker socket và tự xóa thư mục tạm. Thư mục assets phải chứa `public/`. Bài thử xác minh bốn route Logs cũ, trạng thái mặc định, quyền ghi dữ liệu cũ, cấu hình và ID của sự kiện sau khởi động lại.

```sh
python3 -B deploy/standalone/tests/audit_upgrade_smoke.py \
  --previous /path/to/phase18a/portainer \
  --current ./dist/portainer --assets ./dist
```
