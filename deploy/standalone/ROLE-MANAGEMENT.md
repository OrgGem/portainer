# Phase 17 · Quản lý quyền Docker Standalone

Mở **Access control** trong phần quản trị người dùng, tại đường dẫn `#!/roles` hiện có. Chỉ **Portainer administrator** được thay đổi cấu hình. Các cài đặt bảo vệ host, hạ tầng quản lý và phê duyệt triển khai vẫn áp dụng theo chức năng tương ứng.

## Chọn đúng đối tượng

| Khái niệm | Cách dùng |
| --- | --- |
| Group | Dùng lại Team của Portainer. Một user có thể thuộc nhiều Team. Thay đổi thành viên có tác động trên toàn hệ thống. |
| Environment group | Lọc các cột môi trường, chuẩn bị gán hàng loạt. Trong Enforced, thêm môi trường vào nhóm không tự cấp quyền. |
| Role | Tập hành động và phạm vi trong một Docker daemon. Cùng tên ở hai daemon vẫn là hai role độc lập. |
| Linked environments | Local và Agent trỏ cùng Docker daemon dùng chung role và quyết định cấp quyền. Stack được xác định thêm bởi môi trường sở hữu và ID stack. |

Ví dụ, Team **Payments** vận hành dịch vụ API trên production và triển khai trên staging. Tạo role từ mẫu **Operator** trong production, chọn phạm vi **Selected**, chọn stack và service API rồi chỉ giữ quyền xem và restart container cần thiết. Tạo role từ **Deployer** cho staging. Trên **Group access**, gán hai role này cho hai cột tương ứng của Team Payments và xem trước thay đổi. Quyền restart container không bao gồm quyền triển khai lại stack.

## Bốn tab trên cùng trang

1. **Group access** hiển thị ma trận Team × môi trường, thành viên và yêu cầu tham gia đang chờ. Gán một role cho mỗi ô. Thao tác hàng loạt dùng chung một bản xem trước và một transaction.
2. **Roles & permissions** cho phép tạo role theo mẫu, sửa hành động và giới hạn tài nguyên, tắt role hoặc xóa role đã gỡ hết liên kết. Các hành động chỉ dành cho quản trị viên được đánh dấu riêng. **Legacy role settings** mở lại trình chỉnh sửa cũ cho môi trường chưa chuyển đổi.
3. **Effective access** kiểm tra một user, môi trường, hành động và tài nguyên. Đối chiếu quyền đang dùng với cấu hình đề xuất. Khi bỏ trống tài nguyên, kết quả chỉ mô tả quyền sử dụng tính năng. Kiểm tra container theo snapshot có thể trễ hơn Docker thực tế.
4. **History** lưu tối đa 500 thay đổi gần nhất, gồm thời gian, người thao tác, phiên bản, lý do và tóm tắt trước/sau. Đây là nhật ký thay đổi quyền, không ghi lại mọi lần đọc tài nguyên.

## Quy tắc xử lý

- Không có nhóm được gán thì từ chối. Các nhóm cấp cùng một role chỉ tính một lần. Khi các nhóm cấp role khác nhau, chọn **một nhóm nguồn** cho user trong môi trường đó. Không cộng quyền hay tự chọn role có nhiều quyền hơn.
- Khi mất nhóm nguồn, bị đổi role đã chọn hoặc role bị tắt, quyền bị chặn. Xem **Effective access** để chọn lại nhóm còn hợp lệ. Không thể chọn nhóm mà user chưa tham gia.
- Role xác định quyền tối đa. Quy tắc container cụ thể ưu tiên hơn service, tiếp đến là stack. Danh sách hành động riêng chỉ được thu hẹp trong giới hạn role. Danh sách trống chặn toàn bộ, còn kế thừa giữ các hành động của role. Container được tạo lại có ID mới. Dùng service Compose nếu cần giữ quyền qua lần triển khai tiếp theo.
- Chỉ kế thừa service khi xác định được duy nhất project Compose và service thuộc cấu hình stack. Quyền trên stack không tự cấp quyền đọc file volume. Cần cấp riêng quyền browse, download, upload, edit hoặc mkdir. Kiểm tra cài đặt bảo mật của môi trường nếu thao tác bị từ chối dù role cho phép.
- Việc tạo role không tự gán thành viên. Với Team đã gán role, quản lý thành viên qua **Group access**. Kết nối LDAP hoặc OAuth default team có thể phát sinh yêu cầu chờ duyệt. Đồng bộ LDAP thành công mới thu hồi liên kết do LDAP đã quản lý. Các thành viên cũ không có dấu nguồn cần admin rà soát thủ công.
- Các thao tác như thay đổi RBAC, quản trị host, cài đặt hạ tầng, phê duyệt Git và quản lý bí mật chỉ dành cho Portainer administrator. Compose được ủy quyền chịu thêm kiểm tra đường dẫn, quyền container, mạng, volume, nguồn build và cơ chế duyệt của stack. Các cấu hình cũ không làm tăng quyền sau khi bật Enforced.
- Compose được ủy quyền chỉ dùng volume của chính project. Volume trùng tên đã tồn tại nhưng do project khác hoặc tạo thủ công (không có nhãn `com.docker.compose.project` khớp) làm deploy bị từ chối; hãy đổi tên volume hoặc nhờ administrator triển khai.
- Docker API qua Portainer chỉ nhận tham số trên query string. Request có body `application/x-www-form-urlencoded` hoặc `multipart/form-data` khác rỗng bị trả 400, trừ multipart khi build image và upload file. Áp dụng cho mọi người dùng, kể cả administrator.

## Chuyển đổi có kiểm soát

1. Sao lưu dữ liệu Portainer trước khi chuyển đổi. Kiểm tra snapshot của mọi kết nối Local và Agent, đối chiếu các môi trường trùng daemon. Chỉ Docker Standalone Linux có định danh xác minh được mới có thể chuyển đổi. Khi phát hiện thêm kết nối cùng daemon, kiểm tra và liên kết trước khi cấp quyền cho kết nối đó.
2. **Legacy** là mặc định. **Comparison** lưu role đề xuất và giữ nguyên các quyền cũ. Có thể bỏ cấu hình so sánh để quay lại Legacy. Thay đổi thành viên Team là thay đổi thật ngay cả khi đang so sánh, có thể ảnh hưởng tới Kubernetes, registry, Git credential và tài nguyên dùng chung.
3. Xem toàn bộ cảnh báo trước **Enforced**, đặc biệt user mất quyền và triển khai tự động qua webhook hoặc Git. Kiểm tra bằng tài khoản thường. Quyền cấp trực tiếp, quyền từ environment group, ownership và stack policy cũ không cấp thêm quyền cho daemon đã chuyển đổi. Chức năng quản trị cũ vẫn phục vụ các môi trường khác.
4. Chỉ áp dụng khi danh sách ảnh hưởng phù hợp. Nếu có thay đổi đồng thời hoặc Server khởi động lại, tải lại, xem trước rồi xác nhận lại. Không phát lại token xem trước cũ.
5. **Rollback** về Comparison cần một lần xem trước và xác nhận mới. Server từ chối với HTTP 409 khi dấu kiểm tra ban đầu không còn khớp, gồm thay đổi role, liên kết, thành viên hoặc quyền cũ có liên quan. Khi đó cần rà soát và chỉnh quyền hiện hành ngay trong Access control. Không khôi phục trực tiếp dữ liệu cũ nếu chưa đối chiếu các quyền đã thu hồi. Hãy tính đến giới hạn này trước khi chuyển đổi hoặc thay URL, xóa môi trường.

## API và kiểm thử

Các API quản trị dùng tiền tố `/api/roles`. Đọc ma trận bằng `GET /assignments`, cấu hình bằng `GET /environments/{id}`, kiểm tra quyết định bằng `POST /check` và xem lịch sử bằng `GET /history`. Gửi `POST /preview` với `Revision`, `Action` và dữ liệu thay đổi. Gửi lại chính yêu cầu đó cho `POST /apply` kèm `Token` và `Acknowledge` khi được yêu cầu. Xem [OpenAPI](../../api/docs/openapi.yaml) để biết các trường và đường dẫn theo môi trường.

Khi kiểm thử, dùng hai tài khoản thường và một Portainer administrator trên dữ liệu riêng. Xác nhận quyền cũ còn hiệu lực khi so sánh, một role duy nhất khi thực thi và mất quyền ngay ở request sau khi thu hồi, kể cả khi dùng token đã đăng nhập trước đó. Kiểm tra cả hai đường Local và Agent. Dùng Docker API, stack controls và WebSocket để xác minh giới hạn ở Server bên cạnh việc kiểm tra các nút trên giao diện.
