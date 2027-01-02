# Image sync giữa các môi trường

**Portainer Administrator** chọn image ở một môi trường và chép sang một hoặc nhiều môi trường khác. Việc đồng bộ chỉ chạy khi quản trị viên bấm **Start sync**. Không có đồng bộ tự động hay theo lịch.

## Đường đi của dữ liệu

Portainer Server chỉ điều khiển. Image đi thẳng giữa hai Docker host:

| Nguồn → đích                | Cách truyền                                                            |
| --------------------------- | ---------------------------------------------------------------------- |
| Agent → Agent               | Agent nguồn gửi trực tiếp tới Agent đích. Dữ liệu không đi qua Server. |
| Host chạy Portainer → Agent | Server đọc image từ Docker socket của chính nó và gửi tới Agent đích.  |
| Agent → host chạy Portainer | Server nhận luồng từ Agent nguồn và nạp vào Docker của chính nó.       |

## Yêu cầu

- Docker Standalone Linux, kết nối qua Unix socket hoặc Agent có TLS. Không hỗ trợ Swarm qua Agent, Podman, Edge Agent và Docker qua TCP.
- Mọi môi trường Agent tham gia phải chạy **bản Companion Agent có tính năng này**. Cập nhật Server và Agent cùng một phiên bản.
- Khi cả hai đầu là Agent, host nguồn phải kết nối được tới **cổng Agent của host đích** (mặc định `9001`), theo đúng địa chỉ đã khai báo cho môi trường đích. Màn hình kiểm tra trước sẽ báo nếu không kết nối được.
- Host đích phải còn đủ dung lượng đĩa. Portainer không kiểm tra trước, và Docker báo lỗi nếu đĩa đầy.

## Sử dụng

1. Mở **Image sync** ở thanh bên.
2. Chọn môi trường nguồn, các image và các môi trường đích. Chỉ image có tag mới chọn được, và các tag đó được giữ nguyên ở đích.
3. Bấm **Check destinations** để xem trước. Thao tác này không thay đổi gì.

   | Hành động       | Ý nghĩa                                                                             |
   | --------------- | ----------------------------------------------------------------------------------- |
   | Copy            | Truyền image. Cột chi tiết cho biết số layer đích đã có.                            |
   | Add tag only    | Đích đã có đúng image này với tên khác, chỉ gắn thêm tag.                           |
   | Already there   | Đích đã có image và tag, không làm gì.                                              |
   | Will be skipped | Khác kiến trúc CPU, không kết nối được, Agent cũ, hoặc tag đang trỏ tới image khác. |

4. Nếu muốn chuyển tag đang trỏ tới image khác, chọn **Replace a tag that names another image on a destination** rồi kiểm tra lại.
5. Bấm **Start sync**. Phần **Progress and history** hiện tiến độ từng image trên từng đích. Có thể rời trang rồi quay lại xem.

Các lần truyền chạy lần lượt, mỗi lần một image tới một đích. Job mới xếp hàng sau job đang chạy. **Cancel this job** dừng lần truyền đang chạy và bỏ các lần còn lại. Portainer giữ 50 job gần nhất.

## Giới hạn băng thông

Vào **Settings → Image sync → Bandwidth limit (MB/s)**. Mặc định `4`, nhận từ `1` đến `10000`, với 1 MB = 1.000.000 byte. Vì chỉ có một lần truyền tại một thời điểm, đây cũng là giới hạn cho toàn bộ lưu lượng image sync. Giá trị mới áp dụng từ lần truyền kế tiếp, không đổi lần đang chạy.

Giới hạn tính trên dữ liệu đi qua mạng, sau khi nén. Ở 4 MB/s, 1 GB dữ liệu mất khoảng 4 phút.

## Giảm dữ liệu phải truyền

- **Bỏ layer đã có:** chỉ áp dụng khi host đích dùng kho `overlay2` cổ điển. Layer chỉ được bỏ khi đích đã có đủ nó và mọi layer bên dưới. Với kho containerd (`docker info` hiện `io.containerd.snapshotter.v1`), Portainer gửi đầy đủ image: bỏ layer ở đó có thể để lại image thiếu dữ liệu mà Docker không báo lỗi.
- **Nén:** nguồn `overlay2` được nén gzip khi truyền. Nguồn containerd vốn đã lưu layer ở dạng nén.

Sau khi nạp, host đích so kiến trúc, layer, cấu hình và thời điểm tạo của image dưới từng tag với image nguồn. ID image có thể khác giữa hai loại kho, nên Portainer không so ID.

## Khi có lỗi

- Lần truyền lỗi không làm dừng các lần còn lại trong job. Lý do hiện ngay ở dòng đó. Gửi lại job để thử lại: image đã tới đích sẽ hiện **Already there**.
- Agent nguồn khởi động lại thì lần truyền báo lỗi ngay. Không hỏi được tiến độ Agent nguồn liên tục khoảng 90 giây cũng được coi là lỗi, và lần đó không tự gửi lại.
- Lần truyền không nhích thêm byte nào trong 15 phút (ví dụ Docker bị treo) bị dừng, để các job sau vẫn chạy được. Thời gian này tính cả lúc host đích nạp image.
- Portainer Server khởi động lại thì các job chưa xong được đánh dấu **Failed**. Agent nguồn tự dừng gửi khi khoảng 1 phút không được Server hỏi tiến độ.

## Bảo mật

- Chỉ Administrator dùng được trang và API `/api/image_sync`.
- Lệnh từ Server tới Agent được ký như các lệnh Agent khác. Đặt `AGENT_SECRET` cho Agent theo khuyến nghị chung.
- Mỗi lần truyền giữa hai Agent dùng một mã một lần. Agent đích chỉ giữ bản băm của mã, và mã chờ tối đa 15 phút. Agent nguồn không nhận khóa của Server.
- Nơi nhận kiểm tra lại archive trước khi nạp: chỉ các file của một bản xuất image được chấp nhận, danh sách tag được viết lại từ đầu và chỉ gồm các tag đã định. Archive có file lạ, liên kết bất thường hoặc file trùng tên bị từ chối.
- Agent tự ký chứng chỉ, nên Server đọc dấu vân tay chứng chỉ của Agent đích và Agent nguồn chỉ gửi khi chứng chỉ khớp.
- Agent mở thêm hai đường dẫn không cần chữ ký: `/host/image-sync/ping` chỉ trả `204`, và `/host/image-sync/receive/{id}` từ chối mọi yêu cầu không có mã đang chờ.
