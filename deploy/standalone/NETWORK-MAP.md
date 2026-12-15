# Network map

Quản trị viên Portainer có thể mở **Network map** từ thanh bên hoặc **Networks → View map** của một môi trường Docker. Tính năng sử dụng API có sẵn cho Docker trực tiếp và Portainer Agent trên Docker. Không cần cài thêm thành phần trên host. Phiên bản này chưa hỗ trợ Edge Agent, Podman và Kubernetes.

## Xem sơ đồ

1. Chọn các môi trường cần đối chiếu rồi nhấn **Apply selection**. Mỗi cột mang tên và ID môi trường. Khi mở từ **Networks**, trang chọn sẵn môi trường hiện tại.
2. Tìm theo stack, service, container, network, IP hoặc subnet. Bật **Cross-environment only** để giữ lại các đường nối giữa môi trường. **Unused networks** hiển thị thêm các network chưa có liên kết trên bản đồ.
3. Chọn một tài nguyên để xem các liên kết đang hiển thị, địa chỉ IP theo network, thông tin container và cổng đã publish. Chọn tên tài nguyên ở đầu kia để xem tiếp. **Open container** và **Open network** mở trang chi tiết trên đúng môi trường.
4. Kéo nền sơ đồ để di chuyển, bấm **Fit** để thu vừa khung hoặc chuyển sang **List** để đọc từng liên kết. Khi bộ lọc trả về hơn 160 tài nguyên hoặc 400 liên kết, trang dùng danh sách phân trang. Thu hẹp tìm kiếm để xem lại sơ đồ.

| Đường nối | Cách xác định |
| --- | --- |
| Network membership | Docker liệt kê network trong cấu hình của container. Nếu thiếu ID, tên phải là duy nhất trong môi trường. Container đã dừng vẫn có thể còn cấu hình network. |
| Shared overlay | Hai môi trường báo cùng ID network với driver `overlay` và scope `swarm`. Nếu có nhiều môi trường, sơ đồ nối các bản ghi về một bản đại diện. |
| Compose dependency | Nhãn `com.docker.compose.depends_on` trỏ đến service trong cùng project và môi trường. |
| Docker label | Người triển khai chỉ định đích bằng nhãn `io.portainer.network-map.links`. |
| Manual link | Người xem thêm ghi chú trong trình duyệt. |

Các đường nối mô tả cấu hình triển khai. Bản đồ không đo lưu lượng thực tế hay kiểm tra khả năng truy cập. Hai mạng bridge trùng tên, trùng subnet hoặc có container publish cùng cổng vẫn độc lập.

## Ví dụ từ ứng dụng đến PostgreSQL ở môi trường khác

Ở môi trường đích, chọn container PostgreSQL và xem **Label target**. Giả sử môi trường có ID `2`, project Compose là `data` và service là `postgres`. Thêm nhãn vào service nguồn trong Compose của stack ứng dụng.

```yaml
services:
  api:
    labels:
      io.portainer.network-map.links: "2/data/postgres"
```

Sau khi triển khai stack nguồn, chọn cả hai môi trường rồi tải lại bản đồ. Mọi replica của service đích có nhãn Compose tương ứng đều được hiển thị. Nếu cần trỏ theo tên cụ thể, dùng `2/@container/pg-primary` hoặc `2/@network/backend`. Tên trong môi trường đích phải xác định duy nhất một tài nguyên. Có thể khai báo nhiều đích cách nhau bằng dấu phẩy và đặt nhãn trên container hoặc network nguồn.

Để ghi chú mà không cần triển khai lại, vào **Manual links**, chọn **From**, **To**, nhập **Link name** rồi nhấn **Add link**. Dữ liệu lưu trong trình duyệt theo tài khoản Portainer và ID tài nguyên. Nếu tài nguyên được tạo lại với ID mới, xóa ghi chú cũ bằng **Remove** rồi tạo ghi chú mới. Dùng nhãn Docker khi cần chia sẻ với quản trị viên khác.

## Tải dữ liệu

Mỗi lần tải, trang gọi hai API danh sách cho mỗi môi trường đã chọn, tối đa ba môi trường đồng thời. Trang không tự làm mới định kỳ. Nhấn **Refresh** để cập nhật sau khi thay đổi stack hoặc khi Agent kết nối lại. Môi trường lỗi được ghi rõ và các môi trường còn lại vẫn hiển thị. Nếu có tham chiếu chưa giải quyết, kiểm tra cả hai môi trường đã được chọn, tên project, service và ID network.
