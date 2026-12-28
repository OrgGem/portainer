# Phase 18A · Chính sách tài nguyên cho Compose và CI/CD

Quản trị viên Portainer cấu hình tại **Settings → Resource Policies**. Trên Docker Standalone Linux, mở **Monitoring → Resource management → Manage** để đối chiếu từng host. Local và Agent kết nối cùng Docker daemon dùng chung policy, revision, ngân sách và số lượt đang chạy trong một Portainer Server.

## Nguồn cấu hình

| Thiết lập | Giới hạn và cách áp dụng |
| --- | --- |
| [Compose build policy](BUILD-POLICY.md) | Giữ `ComposeBuildPolicy` hiện có, gồm CPU, RAM, cách tính RAM theo tổng hoặc RAM khả dụng, số build, cgroup, mạng host và legacy. Tất cả build đồng thời trên host chia sẻ một trần BuildKit. |
| [Container resource limits](RUNTIME-LIMITS.md) | Giữ `RuntimeResourcePolicy` hiện có, gồm trần container, ngân sách host, disk và log. Static và Hybrid luôn dùng trần CPU/RAM kể cả khi chưa bật giới hạn runtime toàn cục. |
| Compose deployment policy | `DeploymentPolicy` mặc định tắt trên cài đặt mới và dữ liệu cũ. Khi bật, cho phép 1–8 lượt deploy đồng thời trên một daemon, mặc định 1. Khoảng nghỉ 0–3600 giây, mặc định 30 giây, tính từ khi mỗi lượt kết thúc, kể cả thất bại sau khi nhận suất. |
| [Chính sách host](ADAPTIVE-RESOURCES.md) | Giữ `reserveCPU`, `reserveMemory`, `minAvailableMiB`, các quy tắc và thứ tự bảo vệ RAM. Chỉ đặt các giới hạn cần siết thêm trong cột **Host**. Để trống hoặc nhập 0 để kế thừa. |

Lưu riêng từng nhóm ở Settings. Không cần di chuyển dữ liệu. API cũ bỏ qua nhóm chưa gửi. Khi PUT policy host, bỏ qua trường `overrides` sẽ giữ cấu hình đã lưu. Gửi `"overrides": {}` để xóa toàn bộ giới hạn riêng. Gửi revision hiện tại để tránh ghi đè thay đổi từ alias khác.

## Cách đọc kết quả

- **Global** là giá trị ở Settings. **Effective** là cấu hình theo chế độ đã lưu. Xem trạng thái bật/tắt của từng nhóm phía trên bảng. Các cột preview mô phỏng kích hoạt giới hạn riêng của host. Thay đổi chưa lưu chỉ ảnh hưởng bản xem trước.
- **Inherit** và **Observe Only** giữ quy tắc toàn cục. Observe Only lấy mẫu và tính thử, không áp trần riêng của host, tự dừng container hay vô hiệu hóa cấu hình global đã bật. Các giới hạn Docker đã áp trước đó vẫn còn.
- **Static** và **Hybrid** chọn trần thấp hơn, số lượt nhỏ hơn và khoảng nghỉ dài hơn giữa global và host. Tỷ lệ RAM build luôn theo cơ sở tính ở Settings. Không thể bật giới hạn deploy riêng khi global tắt. Thay đổi global chặt hơn sẽ tự giới hạn giá trị đã lưu. Bảng cảnh báo phần xung đột, không xóa cấu hình cũ. Live update không thu nhỏ RAM cứng của workload đang chạy.
- **Capacity** phản ánh mẫu gần nhất theo ngân sách dự kiến. Phần đã dành tính theo nhãn cả container đã dừng, workload nhận quản lý, deployment chờ xác minh và builder hoạt động. Phần RAM còn lại bị giới hạn thêm bởi RAM khả dụng sau dự phòng và cam kết khởi động. Dữ liệu thiếu, quá hạn, vượt ngân sách hoặc vừa sửa policy có thể khiến bảng chưa có số dư. Lần cấp phát thực tế luôn kiểm tra lại.

Ví dụ host 8 CPU, 16 GiB RAM, trần host 80%, dự phòng host 30% và sàn 2 GiB. Ngân sách còn tối đa khoảng 5,6 CPU và 11,2 GiB. Nếu global cho build 50% CPU, 50% RAM tổng và host đặt 25% CPU, 25% RAM, hai build cùng chạy chia sẻ tối đa 2 CPU và 4 GiB. Nếu chỉ còn 3 GiB RAM có thể cấp, builder cần 4 GiB sẽ chờ. Thay đổi số lượt deploy không nhân ngân sách builder.

## Khi CI/CD chạm giới hạn

1. Luồng Compose qua Portainer dùng chung một suất cho lần pull theo yêu cầu, build và Up. Các lần deploy thủ công, tự động và đã duyệt đều đi qua bước này. Force pull hoặc recreate không bỏ qua kiểm tra. Khi hết suất hoặc đang nghỉ, thông báo trả về yêu cầu thử lại. Không có hàng đợi deploy bền vững. Bộ đếm và khoảng nghỉ ở trong bộ nhớ của một Server, được khởi tạo lại khi khởi động Server.
2. Khi bật giới hạn deploy, hệ thống xác nhận daemon trên client Compose ở mỗi bước. Nếu host đang áp chính sách và mẫu không hợp lệ hoặc áp lực vượt ngưỡng, thao tác bị chặn sớm. Các lượt đã nhận suất không bị hủy vì hạ số lượt cho phép. Các kiểm tra an toàn trước build và trước tạo workload vẫn chạy.
3. Tại đầu hàng đợi build, Portainer đọc lại cấu hình. Khi thiếu tài nguyên tạm thời, BuildKit chờ tín hiệu cập nhật tối đa 90 giây, trong thời hạn chung của yêu cầu. Không giữ khóa host trong lúc chờ. Trần không khả thi, mẫu quá cũ, Docker thiếu cgroup hay đổi daemon cần xử lý nguyên nhân trước khi thử lại. Static và Hybrid cần managed builder. Legacy build vẫn giữ lựa chọn cũ và bị chặn trên host đang áp chính sách.
4. Trước Up, hệ thống kiểm tra lại cấp phát runtime, workload thay thế và trạng thái cách ly. Việc cấp suất deploy không cấp phát thêm CPU hoặc RAM. Không tự dừng workload để nhường chỗ cho CI. [Bảo vệ bộ nhớ](MEMORY-PROTECTION.md) là cơ chế riêng có điều kiện kích hoạt và thứ tự ưu tiên riêng.

Phạm vi giới hạn số lượt là luồng deploy stack Compose chuẩn. Công cụ CI gọi Docker trực tiếp, Swarm, Kubernetes, tác vụ config-only, thao tác dừng/xóa và luồng relative-path qua compose-unpacker không dùng bộ đếm này. Cần kiểm soát riêng các tác vụ ngoài Portainer. Tránh bật Static/Hybrid khi Docker chưa hỗ trợ cgroup CPU và RAM hoặc chưa có mẫu đo hợp lệ.
